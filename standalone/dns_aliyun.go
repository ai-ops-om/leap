package standalone

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type aliDNS struct{ apiProvider }

func (p *aliDNS) call(ctx context.Context, action string, params url.Values, out any) error {
	params.Set("Format", "JSON")
	params.Set("Version", "2015-01-09")
	params.Set("Action", action)
	params.Set("AccessKeyId", p.credentials["access_key_id"])
	params.Set("Timestamp", time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	params.Set("SignatureMethod", "HMAC-SHA1")
	params.Set("SignatureVersion", "1.0")
	params.Set("SignatureNonce", randomID(16))
	// Alibaba Cloud RPC v1 signs RFC 3986 parameters before adding Signature.
	canonical := strings.ReplaceAll(params.Encode(), "+", "%20")
	mac := hmac.New(sha1.New, []byte(p.credentials["access_key_secret"]+"&"))
	mac.Write([]byte("POST&%2F&" + url.QueryEscape(canonical)))
	params.Set("Signature", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	req, err := http.NewRequestWithContext(ctx, "POST", "https://alidns.aliyuncs.com/", strings.NewReader(params.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return p.send(req, out)
}
func aliPage(page int) url.Values {
	return url.Values{"PageNumber": {strconv.Itoa(page)}, "PageSize": {"100"}}
}
func (p *aliDNS) Zones(ctx context.Context) ([]Zone, error) {
	var out []Zone
	for page := 1; page <= 100; page++ {
		var resp struct {
			TotalCount *int
			Domains    struct{ Domain []struct{ DomainName string } }
		}
		if err := p.call(ctx, "DescribeDomains", aliPage(page), &resp); err != nil {
			return nil, err
		}
		for _, v := range resp.Domains.Domain {
			out = append(out, Zone{v.DomainName, v.DomainName})
		}
		if resp.TotalCount == nil || len(out) > *resp.TotalCount {
			return nil, errors.New("阿里云域名列表无效")
		}
		if len(out) == *resp.TotalCount {
			return out, nil
		}
		if len(resp.Domains.Domain) == 0 {
			break
		}
	}
	return nil, dnsLimit()
}
func (p *aliDNS) Records(ctx context.Context, z Zone) ([]record, error) {
	var out []record
	for page := 1; page <= 100; page++ {
		var resp struct {
			TotalCount    *int
			DomainRecords struct {
				Record []struct {
					RecordID                      dnsID
					RR, Type, Value, Line, Status string
					TTL                           int
					Locked                        bool
				}
			}
		}
		params := aliPage(page)
		params.Set("DomainName", z.Name)
		if err := p.call(ctx, "DescribeDomainRecords", params, &resp); err != nil {
			return nil, err
		}
		for _, v := range resp.DomainRecords.Record {
			if v.Line == "default" {
				v.Line = ""
			}
			out = append(out, record{ID: string(v.RecordID), Name: dnsRecordName(v.RR, z.Name), Type: v.Type, Value: v.Value, TTL: v.TTL, Line: v.Line, Disabled: v.Locked || v.Status != "ENABLE"})
		}
		if resp.TotalCount == nil || len(out) > *resp.TotalCount {
			return nil, errors.New("阿里云解析记录列表无效")
		}
		if len(out) == *resp.TotalCount {
			return out, nil
		}
		if len(resp.DomainRecords.Record) == 0 {
			break
		}
	}
	return nil, dnsLimit()
}
func (p *aliDNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	params := url.Values{"RR": {dnsRelative(r.Name, z.Name)}, "Type": {r.Type}, "Value": {r.Value}, "TTL": {strconv.Itoa(r.TTL)}}
	action := "AddDomainRecord"
	if r.ID == "" {
		params.Set("DomainName", z.Name)
	} else {
		action = "UpdateDomainRecord"
		params.Set("RecordId", r.ID)
	}
	var resp struct{ RecordID dnsID }
	if err := p.call(ctx, action, params, &resp); err != nil {
		return r, err
	}
	if resp.RecordID == "" || r.ID != "" && string(resp.RecordID) != r.ID {
		return r, errors.New("阿里云未确认记录 ID")
	}
	r.ID = string(resp.RecordID)
	return r, nil
}
func (p *aliDNS) Delete(ctx context.Context, z Zone, r record) error {
	var resp struct{ RecordID dnsID }
	if err := p.call(ctx, "DeleteDomainRecord", url.Values{"RecordId": {r.ID}}, &resp); err != nil {
		return err
	}
	if string(resp.RecordID) != r.ID {
		return errors.New("阿里云未确认删除指定记录")
	}
	return nil
}
