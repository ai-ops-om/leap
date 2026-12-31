package standalone

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestPowerDNSLifecycle(t *testing.T) {
	var mu sync.Mutex
	addresses := map[string]string{}
	var changes []string
	const endpoint = "/dns/api/v1/servers/localhost/zones"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-API-Key") != "private-key" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == endpoint && r.Method == "GET" {
			io.WriteString(w, `[{"name":"Example.com.","id":"example.com.","kind":"Native"},{"name":"other.test.","id":"x","kind":"Slave"}]`)
			return
		}
		if r.URL.Path != endpoint+"/example.com." {
			w.WriteHeader(404)
			return
		}
		if r.Method == "GET" {
			sets := []any{map[string]any{"name": "go.example.com.", "type": "TXT", "records": []any{map[string]string{"content": "untouched"}}}}
			for k, v := range addresses {
				sets = append(sets, map[string]any{"name": "go.example.com.", "type": k, "ttl": 600, "records": []any{map[string]string{"content": v}}})
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "example.com.", "kind": "Native", "name": "example.com.", "rrsets": sets})
			return
		}
		var patch struct {
			RRSets []struct {
				Name, Type, ChangeType string
				TTL                    *int
				Records                []struct {
					Content  string
					Disabled bool
				}
			}
		}
		if r.Method != "PATCH" || json.NewDecoder(r.Body).Decode(&patch) != nil || len(patch.RRSets) != 1 {
			w.WriteHeader(400)
			return
		}
		set := patch.RRSets[0]
		if set.Name != "go.example.com." || set.Type != "A" && set.Type != "AAAA" {
			w.WriteHeader(400)
			return
		}
		switch set.ChangeType {
		case "REPLACE":
			if set.TTL == nil || *set.TTL != 600 || len(set.Records) != 1 || set.Records[0].Disabled {
				w.WriteHeader(422)
				return
			}
			addresses[set.Type] = set.Records[0].Content
		case "DELETE":
			if set.TTL != nil || len(set.Records) != 0 {
				w.WriteHeader(422)
				return
			}
			delete(addresses, set.Type)
		default:
			w.WriteHeader(400)
			return
		}
		changes = append(changes, set.ChangeType+" "+set.Type)
		w.WriteHeader(204)
	}))
	defer api.Close()
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	input := map[string]any{"provider": "powerdns", "name": "Private", "credentials": map[string]string{"endpoint": api.URL + "/dns/", "api_key": "private-key"}}
	w, out := verifiedCall(t, s, "POST", "/api/accounts", input, cookie, csrf)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-key") || len(out["zones"].([]any)) != 1 {
		t.Fatalf("account: %s", w.Body.String())
	}
	id := out["account"].(map[string]any)["id"].(string)
	input["credentials"] = map[string]string{"endpoint": api.URL}
	if w, _ = verifiedCall(t, s, "PUT", "/api/accounts/"+id, input, cookie, csrf); w.Code != 400 {
		t.Fatal("partial credential change")
	}
	input["credentials"] = map[string]string{}
	if w, _ = verifiedCall(t, s, "PUT", "/api/accounts/"+id, input, cookie, csrf); w.Code != 200 {
		t.Fatal("blank edit did not retain credentials")
	}
	a, err := s.account(id)
	if err != nil {
		t.Fatal(err)
	}
	client := newProvider(a)
	z := Zone{"example.com.", "example.com"}
	site := Site{Domain: "go.example.com", Zone: z}
	ctx := context.Background()
	for _, ip := range []string{"203.0.113.8", "203.0.113.9"} {
		rows, err := client.Records(ctx, z)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := planRecords(site, Settings{IPv4: ip, IPv6: "2001:db8::1"}, rows)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range plan {
			saved, err := client.Put(ctx, z, r)
			if err != nil {
				t.Fatal(err)
			}
			site.track(saved)
		}
	}
	rows, err := client.Records(ctx, z)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	addresses["AAAA"] = "2001:db8::2"
	mu.Unlock()
	if err = deleteVerified(ctx, client, z, site.Domain, site.Managed, rows); err == nil {
		t.Fatal("deleted externally modified set")
	}
	mu.Lock()
	addresses["AAAA"] = "2001:db8::1"
	mu.Unlock()
	if err = deleteVerified(ctx, client, z, site.Domain, site.Managed, rows); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(addresses) != 0 || strings.Join(changes, ",") != "REPLACE A,REPLACE AAAA,REPLACE A,DELETE AAAA,DELETE A" {
		t.Fatalf("unexpected changes %v", changes)
	}
}

func TestPowerDNSCredentials(t *testing.T) {
	for _, endpoint := range []string{"https://user:pass@dns.example.com", "http://169.254.169.254", "file:///tmp/key", "https://dns.example.com?token=x", "https://dns.example.com/api/v1/servers/other"} {
		if _, err := encodeCredentials("powerdns", map[string]string{"endpoint": endpoint, "api_key": "x"}); err == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
	secret, err := encodeCredentials("powerdns", map[string]string{"endpoint": "https://dns.example.org/api/v1/", "api_key": "x", "server_id": "ns-1"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeCredentials("powerdns", secret)
	if err != nil || got["endpoint"] != "https://dns.example.org/api/v1" || got["server_id"] != "ns-1" {
		t.Fatal("invalid endpoint normalization")
	}
}

func TestCloudDNSRequests(t *testing.T) {
	for _, tc := range []struct {
		kind, host, auth, zones, rows, change, remove string
	}{
		{"aliyun", "alidns.aliyuncs.com", "", `{"TotalCount":1,"Domains":{"Domain":[{"DomainName":"example.com"}]}}`, `{"TotalCount":1,"DomainRecords":{"Record":[{"RecordId":"42","RR":"go","Type":"A","Value":"203.0.113.1","Status":"ENABLE","Line":"default"}]}}`, `{"RecordId":"42"}`, `{"RecordId":"42"}`},
		{"tencent", "dnspod.tencentcloudapi.com", "TC3-HMAC-SHA256", `{"Response":{"DomainList":[{"Name":"example.com","DomainId":1}]}}`, `{"Response":{"RecordList":[{"RecordId":42,"Name":"go","LineId":"0","Status":"ENABLE","Type":"A","Value":"203.0.113.1"}]}}`, `{"Response":{"RecordId":42}}`, `{"Response":{"RequestId":"removed"}}`},
		{"volcengine", "dns.volcengineapi.com", "HMAC-SHA256", `{"ResponseMetadata":{},"Result":{"Total":1,"Zones":[{"ZID":1,"ZoneName":"example.com"}]}}`, `{"ResponseMetadata":{},"Result":{"TotalCount":1,"Records":[{"RecordID":"42","Host":"go","Line":"default","Type":"A","Value":"203.0.113.1"}]}}`, `{"ResponseMetadata":{},"Result":{"RecordID":"42"}}`, `{"ResponseMetadata":{}}`},
		{"godaddy", "api.godaddy.com", "Bearer", `{"items":[{"domain":"example.com"}]}`, `{"items":[{"recordId":"42","name":"go","type":"A","data":"203.0.113.1"}]}`, `{"recordId":"42"}`, ""},
		{"route53", "route53.amazonaws.com", "AWS4-HMAC-SHA256", `<ListHostedZonesResponse><HostedZones><HostedZone><Id>/hostedzone/Z1</Id><Name>example.com.</Name></HostedZone></HostedZones><IsTruncated>false</IsTruncated></ListHostedZonesResponse>`, `<ListResourceRecordSetsResponse><ResourceRecordSets><ResourceRecordSet><Name>go.example.com.</Name><Type>A</Type><TTL>300</TTL><ResourceRecords><ResourceRecord><Value>203.0.113.1</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></ResourceRecordSets><IsTruncated>false</IsTruncated></ListResourceRecordSetsResponse>`, `<ChangeResourceRecordSetsResponse><ChangeInfo><Status>PENDING</Status></ChangeInfo></ChangeResourceRecordSetsResponse>`, `<ChangeResourceRecordSetsResponse/>`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			c := map[string]string{}
			for _, k := range providerFields[tc.kind] {
				c[k] = "test-key"
			}
			secret, err := encodeCredentials(tc.kind, c)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			client := providerWithClient(Account{Provider: tc.kind, Secret: secret}, &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != tc.host || !strings.HasPrefix(req.Header.Get("Authorization"), tc.auth) || strings.Contains(req.URL.String(), "test-key") {
					t.Fatalf("incorrect endpoint or authentication: %s", req.URL.Host)
				}
				if tc.kind == "aliyun" && (req.FormValue("Signature") == "" || req.FormValue("Action") != []string{"DescribeDomains", "DescribeDomainRecords", "UpdateDomainRecord", "DeleteDomainRecord", "AddDomainRecord"}[calls]) {
					t.Fatal("AliDNS action/signature")
				}
				if tc.kind == "route53" && calls == 2 {
					body, _ := io.ReadAll(req.Body)
					for _, v := range []string{"DELETE", "CREATE", "203.0.113.1", "203.0.113.2"} {
						if !strings.Contains(string(body), v) {
							t.Fatal("not an exact atomic replacement")
						}
					}
				}
				reply := []string{tc.zones, tc.rows, tc.change, tc.remove, tc.change}[calls]
				calls++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)), Header: http.Header{}, Request: req}, nil
			})})
			ctx := context.Background()
			zones, err := client.Zones(ctx)
			if err != nil || len(zones) != 1 || zones[0].Name != "example.com" {
				t.Fatal("zone discovery", err)
			}
			z := zones[0]
			rows, err := client.Records(ctx, z)
			if err != nil || len(rows) != 1 {
				t.Fatal("records", err)
			}
			plan, err := planRecords(Site{Domain: "go.example.com", Zone: z}, Settings{IPv4: "203.0.113.2"}, rows)
			if err != nil || len(plan) != 1 || plan[0].ID == "" {
				t.Fatal("update plan", err)
			}
			saved, err := client.Put(ctx, z, plan[0])
			if err != nil || saved.ID == "" {
				t.Fatal("update", err)
			}
			if err = client.Delete(ctx, z, saved); err != nil {
				t.Fatal("delete", err)
			}
			saved, err = client.Put(ctx, z, record{Name: z.Name, Type: "AAAA", Value: "2001:db8::1", TTL: 600})
			if err != nil || saved.ID == "" || calls != 5 {
				t.Fatal(fmt.Sprintf("create after %d calls", calls), err)
			}
		})
	}
}
