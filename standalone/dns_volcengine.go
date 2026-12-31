package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type volcDNS struct{ apiProvider }

// TrafficRoute authoritative DNS, API 2018-08-01. Requests use the same POST
// JSON form and HMAC-SHA256 derivation as Volcengine's official Go SDK.
func (p *volcDNS) volc(ctx context.Context, action string, input any, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	query := url.Values{"Action": {action}, "Version": {"2018-08-01"}}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://dns.volcengineapi.com/?"+query.Encode(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	signVolcDNS(req, body, p.credentials, time.Now().UTC())
	var envelope struct {
		ResponseMetadata *struct{ Error *struct{ Code string } }
		Result           json.RawMessage
	}
	if err = p.send(req, &envelope); err != nil {
		return err
	}
	if envelope.ResponseMetadata == nil || envelope.ResponseMetadata.Error != nil {
		return fmt.Errorf("火山 DNS %s 失败，请检查凭据和权限", action)
	}
	if output != nil {
		if len(envelope.Result) == 0 || string(envelope.Result) == "null" || json.Unmarshal(envelope.Result, output) != nil {
			return fmt.Errorf("火山 DNS 缺少有效结果")
		}
	}
	return nil
}

func signVolcDNS(req *http.Request, body []byte, credentials map[string]string, now time.Time) {
	date := now.UTC().Format("20060102T150405Z")
	hash := dnsSHA(string(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Date", date)
	req.Header.Set("X-Content-Sha256", hash)
	headers := "content-type;host;x-content-sha256;x-date"
	canonicalHeaders := "content-type:application/json\nhost:" + req.URL.Host + "\nx-content-sha256:" + hash + "\nx-date:" + date + "\n"
	if token := credentials["session_token"]; token != "" {
		req.Header.Set("X-Security-Token", token)
		headers += ";x-security-token"
		canonicalHeaders += "x-security-token:" + token + "\n"
	}
	scope := date[:8] + "/cn-beijing/dns/request"
	canonical := "POST\n/\n" + strings.ReplaceAll(req.URL.Query().Encode(), "+", "%20") + "\n" + canonicalHeaders + "\n" + headers + "\n" + hash
	key := dnsHMAC([]byte(credentials["secret_access_key"]), date[:8])
	for _, v := range []string{"cn-beijing", "dns", "request"} {
		key = dnsHMAC(key, v)
	}
	signature := fmt.Sprintf("%x", dnsHMAC(key, "HMAC-SHA256\n"+date+"\n"+scope+"\n"+dnsSHA(canonical)))
	req.Header.Set("Authorization", "HMAC-SHA256 Credential="+credentials["access_key_id"]+"/"+scope+", SignedHeaders="+headers+", Signature="+signature)
}

func volcZoneID(z Zone) (int64, error) {
	id, err := strconv.ParseInt(z.ID, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("火山 DNS 托管域 ID 无效")
	}
	return id, nil
}

func (p *volcDNS) Zones(ctx context.Context) ([]Zone, error) {
	rows := []Zone{}
	for page := 1; page <= 1000; page++ {
		var result struct {
			Total *int
			Zones []struct {
				ZID      dnsID
				ZoneName string
			}
		}
		if err := p.volc(ctx, "ListZones", map[string]any{"PageNumber": page, "PageSize": 100}, &result); err != nil {
			return nil, err
		}
		if result.Total == nil || *result.Total < 0 {
			return nil, fmt.Errorf("火山 DNS 域名总数无效")
		}
		for _, z := range result.Zones {
			rows = append(rows, Zone{ID: string(z.ZID), Name: z.ZoneName})
		}
		if len(rows) >= *result.Total {
			return rows, nil
		}
		if len(result.Zones) == 0 {
			return nil, fmt.Errorf("火山 DNS 域名分页不完整")
		}
	}
	return nil, fmt.Errorf("火山 DNS 域名列表过大")
}

type volcRecord struct {
	RecordID                dnsID
	Host, Type, Value, Line string
	TTL                     int
	Enable                  *bool
}

func (r volcRecord) record(z Zone) record {
	line := r.Line
	if line == "default" {
		line = ""
	}
	return record{ID: string(r.RecordID), Name: dnsRecordName(r.Host, z.Name), Type: r.Type, Value: r.Value, TTL: r.TTL, Line: line, Disabled: r.Enable != nil && !*r.Enable}
}

func (p *volcDNS) Records(ctx context.Context, z Zone) ([]record, error) {
	id, err := volcZoneID(z)
	if err != nil {
		return nil, err
	}
	rows := []record{}
	for page := 1; page <= 1000; page++ {
		var result struct {
			TotalCount *int
			Records    []volcRecord
		}
		if err = p.volc(ctx, "ListRecords", map[string]any{"ZID": id, "PageNumber": page, "PageSize": 500}, &result); err != nil {
			return nil, err
		}
		if result.TotalCount == nil || *result.TotalCount < 0 {
			return nil, fmt.Errorf("火山 DNS 解析总数无效")
		}
		for _, r := range result.Records {
			rows = append(rows, r.record(z))
		}
		if len(rows) >= *result.TotalCount {
			return rows, nil
		}
		if len(result.Records) == 0 {
			return nil, fmt.Errorf("火山 DNS 解析分页不完整")
		}
	}
	return nil, fmt.Errorf("火山 DNS 解析列表过大")
}

func (p *volcDNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	if r.TTL < 60 || r.TTL > 86400 || r.Disabled {
		return r, fmt.Errorf("火山 DNS 托管记录须启用，TTL 范围为 60–86400 秒")
	}
	if r.Name != z.Name && !strings.HasSuffix(r.Name, "."+z.Name) {
		return r, fmt.Errorf("火山 DNS 记录不属于所选托管域")
	}
	id, err := volcZoneID(z)
	if err != nil {
		return r, err
	}
	line := r.Line
	if line == "" {
		line = "default"
	}
	body := map[string]any{"Host": dnsRelative(r.Name, z.Name), "Type": r.Type, "Value": r.Value, "Line": line, "TTL": r.TTL}
	action := "CreateRecord"
	if r.ID == "" {
		body["ZID"] = id
	} else {
		action = "UpdateRecord"
		body["RecordID"] = r.ID
	}
	var result struct{ RecordID dnsID }
	if err = p.volc(ctx, action, body, &result); err != nil {
		return r, err
	}
	if result.RecordID == "" {
		return r, fmt.Errorf("火山 DNS 未返回解析记录 ID")
	}
	r.ID = string(result.RecordID)
	return r, nil
}

func (p *volcDNS) Delete(ctx context.Context, z Zone, r record) error {
	if r.ID == "" {
		return fmt.Errorf("火山 DNS 记录 ID 缺失")
	}
	return p.volc(ctx, "DeleteRecord", map[string]any{"RecordID": r.ID}, nil)
}
