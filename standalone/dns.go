package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

type record struct {
	ID, Name, Type, Value, Line string
	Disabled                    bool
	TTL                         int
	Proxied                     bool
	previous                    *record // Original RRset for providers without per-record IDs.
}
type DNS interface {
	Zones(context.Context) ([]Zone, error)
	Records(context.Context, Zone) ([]record, error)
	Put(context.Context, Zone, record) (record, error)
	Delete(context.Context, Zone, record) error
}
type provider struct {
	kind, secret string
	client       *http.Client
}

func (p *provider) request(ctx context.Context, method, endpoint string, body []byte, form bool, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("无法建立 DNS 请求")
	}
	if form {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+p.secret)
	}
	req.Header.Set("User-Agent", "Caddy-Standalone/1")
	resp, err := p.client.Do(req)
	if err != nil {
		return errors.New("无法连接域名服务商，请检查服务器网络后重试")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
	if err != nil || len(b) > 4<<20 {
		return errors.New("DNS 响应过大或读取失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("域名服务商返回 HTTP %d，请检查密钥权限或稍后重试", resp.StatusCode)
	}
	if err = json.Unmarshal(b, out); err != nil {
		return errors.New("域名服务商返回了无法识别的数据")
	}
	return nil
}
func (p *provider) cf(ctx context.Context, method, path string, body any, out any) error {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	var response struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
	}
	if err := p.request(ctx, method, "https://api.cloudflare.com/client/v4"+path, raw, false, &response); err != nil {
		return err
	}
	if !response.Success {
		return errors.New("Cloudflare 拒绝了请求，请确认 API Token 包含区域读取和 DNS 编辑权限")
	}
	return json.Unmarshal(response.Result, out)
}

type dnsID string

func (id *dnsID) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*id = dnsID(s)
	} else {
		*id = dnsID(string(b))
	}
	return nil
}
func (p *provider) pod(ctx context.Context, action string, values url.Values, out any) error {
	values.Set("login_token", p.secret)
	values.Set("format", "json")
	values.Set("lang", "cn")
	values.Set("error_on_empty", "no")
	var raw json.RawMessage
	if err := p.request(ctx, "POST", "https://dnsapi.cn/"+action, []byte(values.Encode()), true, &raw); err != nil {
		return err
	}
	var status struct{ Status struct{ Code dnsID } }
	if err := json.Unmarshal(raw, &status); err != nil {
		return errors.New("DNSPod 响应无效")
	}
	if status.Status.Code != "1" {
		code := string(status.Status.Code)
		if _, err := strconv.Atoi(code); err != nil {
			return errors.New("DNSPod 响应缺少状态码")
		}
		return fmt.Errorf("DNSPod 拒绝请求（%s），请检查 Token ID、Token 和域名权限", code)
	}
	return json.Unmarshal(raw, out)
}
func (p *provider) Zones(ctx context.Context) ([]Zone, error) {
	out := []Zone{}
	for page := 0; page < 100; page++ {
		if p.kind == "cloudflare" {
			var rows []struct{ ID, Name, Status string }
			if err := p.cf(ctx, "GET", fmt.Sprintf("/zones?per_page=50&page=%d", page+1), nil, &rows); err != nil {
				return nil, err
			}
			for _, r := range rows {
				if r.Status == "active" {
					out = append(out, Zone{r.ID, r.Name})
				}
			}
			if len(rows) < 50 {
				return out, nil
			}
		} else if p.kind == "dnspod" {
			var response struct {
				Domains []struct {
					ID   dnsID
					Name string
				}
			}
			if err := p.pod(ctx, "Domain.List", url.Values{"offset": {strconv.Itoa(page * 100)}, "length": {"100"}}, &response); err != nil {
				return nil, err
			}
			for _, r := range response.Domains {
				out = append(out, Zone{string(r.ID), r.Name})
			}
			if len(response.Domains) < 100 {
				return out, nil
			}
		} else {
			return nil, errors.New("不支持此域名服务商")
		}
	}
	return nil, errors.New("域名数量超过安全读取上限，请缩小账号授权范围")
}
func (p *provider) Records(ctx context.Context, z Zone) ([]record, error) {
	out := []record{}
	for page := 0; page < 100; page++ {
		if p.kind == "cloudflare" {
			var rows []struct {
				ID, Name, Type, Content string
				TTL                     int
				Proxied                 bool
			}
			if err := p.cf(ctx, "GET", fmt.Sprintf("/zones/%s/dns_records?per_page=100&page=%d", url.PathEscape(z.ID), page+1), nil, &rows); err != nil {
				return nil, err
			}
			for _, r := range rows {
				out = append(out, record{ID: r.ID, Name: r.Name, Type: r.Type, Value: r.Content, TTL: r.TTL, Proxied: r.Proxied})
			}
			if len(rows) < 100 {
				return out, nil
			}
		} else {
			var response struct {
				Records []struct {
					ID, TTL                    dnsID
					Name, Type, Value, Enabled string
					LineID                     string `json:"line_id"`
				}
			}
			if err := p.pod(ctx, "Record.List", url.Values{"domain_id": {z.ID}, "offset": {strconv.Itoa(page * 100)}, "length": {"100"}}, &response); err != nil {
				return nil, err
			}
			for _, r := range response.Records {
				name := r.Name
				if name == "@" {
					name = z.Name
				} else if !strings.HasSuffix(name, "."+z.Name) {
					name += "." + z.Name
				}
				ttl, _ := strconv.Atoi(string(r.TTL))
				out = append(out, record{ID: string(r.ID), Name: name, Type: r.Type, Value: r.Value, TTL: ttl, Line: r.LineID, Disabled: r.Enabled == "0"})
			}
			if len(response.Records) < 100 {
				return out, nil
			}
		}
	}
	return nil, errors.New("解析记录过多，未执行修改，请缩小范围")
}
func (p *provider) Put(ctx context.Context, z Zone, r record) (record, error) {
	if p.kind == "cloudflare" {
		path := "/zones/" + url.PathEscape(z.ID) + "/dns_records"
		method := "POST"
		if r.ID != "" {
			path += "/" + url.PathEscape(r.ID)
			method = "PATCH"
		}
		var response struct{ ID, Name, Type, Content string }
		err := p.cf(ctx, method, path, map[string]any{"name": r.Name, "type": r.Type, "content": r.Value, "ttl": 300, "proxied": false}, &response)
		if err != nil {
			return r, err
		}
		if response.ID == "" || response.Name != r.Name || response.Type != r.Type || !sameAddress(response.Content, r.Value) {
			return r, errors.New("DNS 更新未得到完整确认，请重试核对")
		}
		r.ID = response.ID
		return r, nil
	}
	relative := strings.TrimSuffix(r.Name, "."+z.Name)
	if r.Name == z.Name {
		relative = "@"
	}
	values := url.Values{"domain_id": {z.ID}, "sub_domain": {relative}, "record_type": {r.Type}, "record_line_id": {"0"}, "value": {r.Value}, "ttl": {"600"}}
	action := "Record.Create"
	if r.ID != "" {
		action = "Record.Modify"
		values.Set("record_id", r.ID)
	}
	var response struct{ Record struct{ ID dnsID } }
	if err := p.pod(ctx, action, values, &response); err != nil {
		return r, err
	}
	if response.Record.ID == "" {
		return r, errors.New("DNSPod 未确认记录 ID，请重试核对")
	}
	r.ID = string(response.Record.ID)
	return r, nil
}
func normalizeDomain(raw string) (string, error) {
	name, err := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), ".")))
	if err != nil || len(name) > 253 || !strings.Contains(name, ".") {
		return "", errors.New("请填写完整域名，例如 go.example.com，不要填写 http:// 或路径")
	}
	if _, e := netip.ParseAddr(name); e == nil {
		return "", errors.New("入口请填写域名，而不是 IP")
	}
	for _, part := range strings.Split(name, ".") {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return "", errors.New("域名格式不正确")
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", errors.New("域名格式不正确")
			}
		}
	}
	return name, nil
}
func normalizeTarget(raw, domain string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(raw, "\r\n{}") {
		return "", errors.New("跳转地址请填写完整的 http:// 或 https:// 地址")
	}
	if strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), domain) {
		return "", errors.New("跳转地址不能与入口域名相同，否则会循环跳转")
	}
	return u.String(), nil
}
func validateSettings(v Settings) (Settings, error) {
	for _, item := range []struct {
		value *string
		v4    bool
	}{{&v.IPv4, true}, {&v.IPv6, false}} {
		*item.value = strings.TrimSpace(*item.value)
		if *item.value == "" {
			continue
		}
		ip, err := netip.ParseAddr(*item.value)
		if err != nil || ip.Is4() != item.v4 || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			return v, errors.New("请填写有效的服务器 IPv4 / IPv6 地址")
		}
		*item.value = ip.String()
	}
	if v.IPv4 == "" && v.IPv6 == "" {
		return v, errors.New("至少填写一个服务器 IP 地址")
	}
	return v, nil
}

// planRecords refuses ambiguous record sets; unrelated MX/TXT and other hosts are untouched.
func planRecords(site Site, settings Settings, records []record) ([]record, error) {
	desired := map[string]string{"A": settings.IPv4, "AAAA": settings.IPv6}
	existing := map[string][]record{}
	for _, r := range records {
		if strings.TrimSuffix(strings.ToLower(r.Name), ".") != site.Domain {
			continue
		}
		// Zone-apex NS records identify the authoritative servers and coexist with A/AAAA.
		if r.Type == "CNAME" || (r.Type == "NS" && site.Domain != site.Zone.Name) {
			return nil, errors.New("入口域名已有 CNAME / NS 记录，请在服务商处处理冲突后重试")
		}
		if r.Type == "A" || r.Type == "AAAA" {
			if r.Disabled || r.Line != "" && r.Line != "0" {
				return nil, errors.New("入口已有停用或分线路解析，请先在服务商处整理为默认线路")
			}
			existing[r.Type] = append(existing[r.Type], r)
		}
	}
	plan := []record{}
	for _, kind := range []string{"A", "AAAA"} {
		rows := existing[kind]
		ip := desired[kind]
		if len(rows) > 1 {
			return nil, errors.New("入口域名有多条同类型解析，请保留一条默认记录后重试")
		}
		if ip == "" {
			if len(rows) > 0 {
				return nil, errors.New("入口已有另一种 IP 解析，但未填写对应服务器 IP；请补齐 IP 或先移除旧记录")
			}
			continue
		}
		r := record{Name: site.Domain, Type: kind, Value: ip, TTL: 600}
		if len(rows) == 1 {
			if rows[0].ID == "" {
				return nil, errors.New("域名服务商未提供记录 ID")
			}
			r.ID = rows[0].ID
			r.previous = &rows[0]
			if sameAddress(rows[0].Value, ip) && !rows[0].Proxied {
				continue
			}
		}
		plan = append(plan, r)
	}
	return plan, nil
}
