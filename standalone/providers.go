package standalone

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var providerFields = map[string][]string{
	"cloudflare": {"token"},
	"dnspod":     {"token_id", "token"},
	"tencent":    {"secret_id", "secret_key"},
	"aliyun":     {"access_key_id", "access_key_secret"},
	"volcengine": {"access_key_id", "secret_access_key"},
	"route53":    {"access_key_id", "secret_access_key"},
	"godaddy":    {"pat"},
	"powerdns":   {"endpoint", "server_id", "api_key"},
}

func knownProvider(kind string) bool { return len(providerFields[kind]) != 0 }

func encodeCredentials(kind string, fields map[string]string) (string, error) {
	if !knownProvider(kind) {
		return "", errors.New("不支持此域名服务商")
	}
	c := map[string]string{}
	for k, v := range fields {
		if len(v) > 4096 || strings.ContainsAny(v, "\r\n\x00") {
			return "", errors.New("凭据格式不正确")
		}
		c[k] = strings.TrimSpace(v)
	}
	if kind == "powerdns" {
		if c["server_id"] == "" {
			c["server_id"] = "localhost"
		}
		if err := validatePowerDNS(c); err != nil {
			return "", err
		}
	}
	for _, k := range providerFields[kind] {
		if c[k] == "" {
			return "", errors.New("请完整填写解析商的连接信息和密钥")
		}
	}
	if len(c) != len(providerFields[kind]) {
		return "", errors.New("解析商凭据包含未知字段")
	}
	// Keep the original token formats for existing installations and backups.
	switch kind {
	case "cloudflare":
		return c["token"], nil
	case "dnspod":
		if strings.Contains(c["token_id"], ",") {
			return "", errors.New("DNSPod Token ID 格式不正确")
		}
		return c["token_id"] + "," + c["token"], nil
	}
	raw, err := json.Marshal(c)
	return string(raw), err
}
func decodeCredentials(kind, secret string) (map[string]string, error) {
	c := map[string]string{}
	switch kind {
	case "cloudflare":
		c["token"] = secret
	case "dnspod":
		c["token_id"], c["token"], _ = strings.Cut(secret, ",")
	default:
		if json.Unmarshal([]byte(secret), &c) != nil || c == nil {
			return nil, errors.New("请重新填写 DNS 凭据")
		}
	}
	encoded, err := encodeCredentials(kind, c)
	if err == nil && kind == "powerdns" {
		err = json.Unmarshal([]byte(encoded), &c)
	}
	return c, err
}

type apiProvider struct {
	credentials map[string]string
	client      *http.Client
}

func newProvider(a Account) DNS {
	return providerWithClient(a, &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
}
func providerWithClient(a Account, client *http.Client) DNS {
	c, err := decodeCredentials(a.Provider, a.Secret)
	if err != nil {
		return &provider{client: client}
	}
	p := apiProvider{credentials: c, client: client}
	switch a.Provider {
	case "powerdns":
		return &powerDNS{p}
	case "aliyun":
		return &aliDNS{p}
	case "tencent":
		return &tencentDNS{p}
	case "volcengine":
		return &volcDNS{p}
	case "godaddy":
		return &goDaddyDNS{p}
	case "route53":
		return newRoute53(c, client)
	default:
		return &provider{kind: a.Provider, secret: a.Secret, client: client}
	}
}

func (p *apiProvider) send(req *http.Request, out any) error {
	resp, err := p.client.Do(req)
	if err != nil {
		return errors.New("无法连接解析商，请检查网络、API 地址和证书")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("解析商返回 HTTP %d，请检查 API 地址、密钥和权限", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if err != nil || len(raw) > 8<<20 {
		return errors.New("解析商返回的数据过大或读取失败")
	}
	if out != nil && (bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, out) != nil) {
		return errors.New("解析商响应格式无效，请检查 API 地址")
	}
	return nil
}

func dnsLimit() error { return errors.New("DNS 列表超过分页上限，未执行修改") }
func dnsRelative(name, zone string) string {
	if name == zone {
		return "@"
	}
	return strings.TrimSuffix(name, "."+zone)
}
func dnsRecordName(name, zone string) string {
	if name == "" || name == "@" {
		return zone
	}
	return strings.ToLower(name) + "." + zone
}
func rrsetID(name, kind string) string {
	return strings.ToLower(strings.TrimSuffix(name, ".")) + "|" + kind
}
