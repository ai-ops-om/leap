package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

type powerDNS struct{ apiProvider }

var powerServerID = regexp.MustCompile("^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,127}$")

func validatePowerDNS(c map[string]string) error {
	u, err := url.Parse(c["endpoint"])
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("请填写 PowerDNS API 地址，例如 https://dns.example.com，不要带账号、参数或密钥")
	}
	if ip, e := netip.ParseAddr(u.Hostname()); e == nil && (ip.Unmap().IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified()) {
		return errors.New("PowerDNS 地址无效")
	}
	if !powerServerID.MatchString(c["server_id"]) {
		return errors.New("服务器 ID 格式不正确，通常为 localhost")
	}
	path := strings.TrimRight(u.Path, "/")
	if strings.Contains(path, "/api/v1/") || strings.Contains(path, "/../") {
		return errors.New("请将地址填写到 /api/v1 为止，服务器 ID 请单独填写")
	}
	if !strings.HasSuffix(path, "/api/v1") {
		path += "/api/v1"
	}
	u.Path = path
	c["endpoint"] = u.String()
	return nil
}

func (p *powerDNS) call(ctx context.Context, id string, change any, out any) error {
	endpoint := p.credentials["endpoint"] + "/servers/" + p.credentials["server_id"] + "/zones"
	if id != "" {
		if id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
			return errors.New("PowerDNS 区域 ID 无效")
		}
		endpoint += "/" + url.PathEscape(id)
	}
	method := http.MethodGet
	var body []byte
	if change != nil {
		method = http.MethodPatch
		body, _ = json.Marshal(map[string]any{"rrsets": []any{change}})
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("PowerDNS API 地址无效")
	}
	req.Header.Set("X-API-Key", p.credentials["api_key"])
	req.Header.Set("Accept", "application/json")
	if change != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return p.send(req, out)
}

type powerZone struct{ ID, Name, Kind string }

func (z powerZone) writable() bool {
	switch strings.ToLower(z.Kind) {
	case "native", "master", "primary":
		return true
	}
	return false
}
func (p *powerDNS) Zones(ctx context.Context) ([]Zone, error) {
	var rows []powerZone
	if err := p.call(ctx, "", nil, &rows); err != nil {
		return nil, err
	}
	zones := []Zone{}
	for _, row := range rows {
		if name, err := normalizeDomain(row.Name); err == nil && row.ID != "" && row.writable() {
			zones = append(zones, Zone{row.ID, name})
		}
	}
	return zones, nil
}
func (p *powerDNS) Records(ctx context.Context, z Zone) ([]record, error) {
	var zone struct {
		powerZone
		RRSets []struct {
			Name, Type string
			TTL        int
			Records    []struct {
				Content  string
				Disabled bool
			}
		}
	}
	if err := p.call(ctx, z.ID, nil, &zone); err != nil {
		return nil, err
	}
	if !zone.writable() || zone.ID != z.ID || !strings.EqualFold(strings.TrimSuffix(zone.Name, "."), z.Name) || zone.RRSets == nil {
		return nil, errors.New("PowerDNS 未返回完整的可写区域，请核对主域名和权限")
	}
	rows := []record{}
	for _, set := range zone.RRSets {
		name := strings.TrimSuffix(strings.ToLower(set.Name), ".")
		kind := strings.ToUpper(set.Type)
		if kind == "ALIAS" || kind == "LUA" {
			kind = "CNAME"
		}
		for _, v := range set.Records {
			rows = append(rows, record{ID: rrsetID(name, kind), Name: name, Type: kind, Value: v.Content, Disabled: v.Disabled, TTL: set.TTL})
		}
	}
	return rows, nil
}

// The API replaces a whole RRset, so re-read the exact owner/type immediately
// before PATCH. Stop if another writer changed it since planning the operation.
func (p *powerDNS) change(ctx context.Context, z Zone, r record, remove bool) error {
	rows, err := p.Records(ctx, z)
	if err != nil {
		return err
	}
	expected := r.previous
	if remove {
		expected = &r
	}
	found := false
	for _, v := range rows {
		if !nameMatches(v, r.Name) {
			continue
		}
		if v.Type == "CNAME" || v.Type == "NS" && r.Name != z.Name {
			return errors.New("PowerDNS 存在别名或委派冲突")
		}
		if v.Type != r.Type {
			continue
		}
		if found || expected == nil || v.ID != expected.ID || !plainAddress(v) || !sameAddress(v.Value, expected.Value) || v.TTL != expected.TTL {
			return errors.New("PowerDNS 记录已变化，请重新核对")
		}
		found = true
	}
	if found != (expected != nil) {
		return errors.New("PowerDNS 记录状态已变化，请重试")
	}
	set := map[string]any{"name": r.Name + ".", "type": r.Type}
	if remove {
		set["changetype"] = "DELETE"
		set["records"] = []any{}
	} else {
		set["changetype"] = "REPLACE"
		set["ttl"] = r.TTL
		set["records"] = []any{map[string]any{"content": r.Value, "disabled": false}}
	}
	return p.call(ctx, z.ID, set, nil)
}
func (p *powerDNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	err := p.change(ctx, z, r, false)
	r.ID = rrsetID(r.Name, r.Type)
	return r, err
}
func (p *powerDNS) Delete(ctx context.Context, z Zone, r record) error {
	return p.change(ctx, z, r, true)
}
