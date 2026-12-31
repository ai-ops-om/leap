package standalone

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type goDaddyDNS struct{ apiProvider }
type tencentDNS struct{ apiProvider }

func (p *goDaddyDNS) request(ctx context.Context, method, endpoint string, body, out any) error {
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("GoDaddy 地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+p.credentials["pat"])
	req.Header.Set("Content-Type", "application/json")
	return p.send(req, out)
}

// GoDaddy v3 PAT uses individual record IDs; no whole-record-set replacement.
type gdRecord struct {
	ID               dnsID `json:"recordId"`
	Name, Type, Data string
	TTL              int `json:"ttl"`
}

func (r gdRecord) record(z Zone) record {
	return record{ID: string(r.ID), Name: dnsRecordName(r.Name, z.Name), Type: r.Type, Value: r.Data, TTL: r.TTL}
}
func (p *goDaddyDNS) Zones(ctx context.Context) ([]Zone, error) {
	out := []Zone{}
	endpoint := "https://api.godaddy.com/v3/domains/domain-names?pageSize=100"
	for page := 0; page < 100; page++ {
		var resp struct {
			Items []struct{ Domain string }
			Links []struct{ Rel, Href string }
		}
		if e := p.request(ctx, "GET", endpoint, nil, &resp); e != nil {
			return nil, e
		}
		for _, r := range resp.Items {
			out = append(out, Zone{ID: r.Domain, Name: r.Domain})
		}
		next := ""
		for _, link := range resp.Links {
			if link.Rel == "next" {
				u, e := url.Parse(link.Href)
				if e != nil {
					return nil, e
				}
				base, _ := url.Parse("https://api.godaddy.com")
				u = base.ResolveReference(u)
				if u.Scheme != "https" || u.Host != "api.godaddy.com" || u.User != nil || u.Path != "/v3/domains/domain-names" {
					return nil, fmt.Errorf("GoDaddy 分页地址无效")
				}
				next = u.String()
			}
		}
		if next == "" {
			return out, nil
		}
		endpoint = next
	}
	return nil, dnsLimit()
}
func (p *goDaddyDNS) Records(ctx context.Context, z Zone) ([]record, error) {
	out := []record{}
	for page := 1; page <= 100; page++ {
		var resp struct{ Items []gdRecord }
		if e := p.request(ctx, "GET", fmt.Sprintf("https://api.godaddy.com/v3/domains/zones/%s/dns-records?page=%d&pageSize=100", url.PathEscape(z.Name), page), nil, &resp); e != nil {
			return nil, e
		}
		for _, r := range resp.Items {
			out = append(out, r.record(z))
		}
		if len(resp.Items) < 100 {
			return out, nil
		}
	}
	return nil, dnsLimit()
}
func (p *goDaddyDNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	endpoint := "https://api.godaddy.com/v3/domains/zones/" + url.PathEscape(z.Name) + "/dns-records"
	method := "POST"
	if r.ID != "" {
		endpoint += "/" + url.PathEscape(r.ID)
		method = "PUT"
	}
	var result gdRecord
	e := p.request(ctx, method, endpoint, map[string]any{"name": dnsRelative(r.Name, z.Name), "type": r.Type, "data": r.Value, "ttl": r.TTL}, &result)
	if e == nil && result.ID == "" && r.ID != "" {
		return r, nil
	}
	if result.ID != "" {
		r.ID = string(result.ID)
	}
	return r, e
}
func (p *goDaddyDNS) Delete(ctx context.Context, z Zone, r record) error {
	return p.request(ctx, "DELETE", "https://api.godaddy.com/v3/domains/zones/"+url.PathEscape(z.Name)+"/dns-records/"+url.PathEscape(r.ID), nil, nil)
}
func dnsHMAC(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}
func dnsSHA(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// Tencent Cloud TC3-HMAC-SHA256. No credentials are put into query strings.
func (p *tencentDNS) tencent(ctx context.Context, action string, body, out any) error {
	b, e := json.Marshal(body)
	if e != nil {
		return e
	}
	stamp := time.Now().UTC()
	date := stamp.Format("2006-01-02")
	timestamp := strconv.FormatInt(stamp.Unix(), 10)
	host := "dnspod.tencentcloudapi.com"
	canonical := "POST\n/\n\ncontent-type:application/json\nhost:" + host + "\n\ncontent-type;host\n" + dnsSHA(string(b))
	scope := date + "/dnspod/tc3_request"
	toSign := "TC3-HMAC-SHA256\n" + timestamp + "\n" + scope + "\n" + dnsSHA(canonical)
	key := dnsHMAC([]byte("TC3"+p.credentials["secret_key"]), date)
	key = dnsHMAC(key, "dnspod")
	key = dnsHMAC(key, "tc3_request")
	signature := hex.EncodeToString(dnsHMAC(key, toSign))
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+host+"/", bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", "2021-03-23")
	req.Header.Set("X-TC-Timestamp", timestamp)
	req.Header.Set("Authorization", "TC3-HMAC-SHA256 Credential="+p.credentials["secret_id"]+"/"+scope+", SignedHeaders=content-type;host, Signature="+signature)
	var response struct{ Response json.RawMessage }
	if e = p.send(req, &response); e != nil {
		return e
	}
	var envelope struct {
		Error     *struct{ Code, Message string }
		RequestID string `json:"RequestId"`
	}
	if e = json.Unmarshal(response.Response, &envelope); e != nil {
		return e
	}
	if envelope.Error != nil {
		return fmt.Errorf("腾讯云 DNSPod %s 失败，请检查凭据和 DNS 权限", action)
	}
	return json.Unmarshal(response.Response, out)
}
func (p *tencentDNS) Zones(ctx context.Context) ([]Zone, error) {
	out := []Zone{}
	for offset := 0; offset < 10000; offset += 100 {
		var resp struct {
			DomainCountInfo struct{ AllTotal int }
			DomainList      []struct {
				DomainID dnsID `json:"DomainId"`
				Name     string
			}
		}
		if e := p.tencent(ctx, "DescribeDomainList", map[string]any{"Offset": offset, "Limit": 100}, &resp); e != nil {
			return nil, e
		}
		for _, r := range resp.DomainList {
			out = append(out, Zone{ID: string(r.DomainID), Name: r.Name})
		}
		if len(resp.DomainList) < 100 {
			return out, nil
		}
	}
	return nil, dnsLimit()
}

type tcRecord struct {
	ID                        dnsID `json:"RecordId"`
	Name, Type, Value, LineID string
	TTL                       int
	Status                    string
}

func (p *tencentDNS) Records(ctx context.Context, z Zone) ([]record, error) {
	out := []record{}
	for offset := 0; offset < 10000; offset += 100 {
		var resp struct{ RecordList []tcRecord }
		if e := p.tencent(ctx, "DescribeRecordList", map[string]any{"Domain": z.Name, "Offset": offset, "Limit": 100, "ErrorOnEmpty": "no"}, &resp); e != nil {
			return nil, e
		}
		for _, r := range resp.RecordList {
			line := r.LineID
			if line == "0" {
				line = ""
			}
			out = append(out, record{ID: string(r.ID), Name: dnsRecordName(r.Name, z.Name), Type: r.Type, Value: r.Value, TTL: r.TTL, Line: line, Disabled: r.Status != "ENABLE" && r.Status != ""})
		}
		if len(resp.RecordList) < 100 {
			return out, nil
		}
	}
	return nil, dnsLimit()
}
func (p *tencentDNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	line := r.Line
	if line == "" {
		line = "0"
	}
	// API 3.0 requires RecordLine even when RecordLineId is supplied. The ID
	// takes precedence, so the mandatory default name does not change a region.
	body := map[string]any{"Domain": z.Name, "SubDomain": dnsRelative(r.Name, z.Name), "RecordType": r.Type, "RecordLine": "默认", "RecordLineId": line, "Value": r.Value, "TTL": r.TTL}
	action := "CreateRecord"
	if r.ID != "" {
		id, e := strconv.ParseUint(r.ID, 10, 64)
		if e != nil {
			return r, e
		}
		body["RecordId"] = id
		action = "ModifyRecord"
	}
	var resp struct {
		RecordID dnsID `json:"RecordId"`
	}
	e := p.tencent(ctx, action, body, &resp)
	if resp.RecordID != "" {
		r.ID = string(resp.RecordID)
	}
	return r, e
}
func (p *tencentDNS) Delete(ctx context.Context, z Zone, r record) error {
	id, e := strconv.ParseUint(r.ID, 10, 64)
	if e != nil {
		return e
	}
	return p.tencent(ctx, "DeleteRecord", map[string]any{"Domain": z.Name, "RecordId": id}, &struct{}{})
}
