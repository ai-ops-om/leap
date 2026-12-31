package standalone

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"slices"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
)

func TestZoneEnforcementBeforeAnySiteOrDNSChanges(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	dns := &fakeDNS{zones: []Zone{{ID: "one", Name: "example.com"}, {ID: "two", Name: "other.net"}, {ID: "child", Name: "delegated.example.com"}}}
	s.factory = func(a Account) DNS { return dns }
	_, account := verifiedCall(t, s, "POST", "/api/accounts", map[string]string{"name": "test", "provider": "cloudflare", "token": "test-only"}, cookie, csrf)
	id := account["account"].(map[string]any)["id"]
	verifiedCall(t, s, "PUT", "/api/settings", Settings{IPv4: "203.0.113.1"}, cookie, csrf)
	input := map[string]any{"domain": "go.example.com", "targets": []string{"one.example.org", "two.example.org"}, "zone": Zone{ID: "one", Name: "forged.invalid"}, "account_id": id, "enabled": true}
	for _, domain := range []string{"a.b.example.com", "notexample.com", "outside.test", "www.other.net", "*.example.com", "delegated.example.com", "go.delegated.example.com", "example.com.other.net"} {
		input["domain"] = domain
		w, _ := verifiedCall(t, s, "POST", "/api/sites", input, cookie, csrf)
		if w.Code != 400 || len(s.store.state.Sites) != 0 || len(dns.writes) != 0 {
			t.Fatalf("unmanaged domain accepted: %s", domain)
		}
	}
	input["domain"] = "example.com"
	input["manual"] = true
	w, _ := verifiedCall(t, s, "POST", "/api/sites", input, cookie, csrf)
	if w.Code != 400 {
		t.Fatal("accepted manual bypass")
	}
	delete(input, "manual")
	w, _ = verifiedCall(t, s, "POST", "/api/sites", input, cookie, csrf)
	if w.Code != 200 || len(dns.writes) != 1 {
		t.Fatal(w.Body.String())
	}
	v := s.store.state.Sites[0]
	if v.Zone.Name != "example.com" || v.Targets[1] != "https://two.example.org" || len(v.Managed) != 1 {
		t.Fatal("mapping missing")
	}
	input["targets"] = []string{"two.example.org", "third.example.org"}
	w, _ = verifiedCall(t, s, "POST", "/api/sites", input, cookie, csrf)
	if w.Code != 200 || len(s.store.state.Sites[0].Targets) != 3 || len(dns.writes) != 1 {
		t.Fatal("duplicate domain merge changed DNS")
	}
	dns.zones = nil
	w, _ = verifiedCall(t, s, "POST", "/api/sites", input, cookie, csrf)
	if w.Code != 400 {
		t.Fatal("revoked zone allowed append")
	}
	w, _ = verifiedCall(t, s, "POST", "/api/sites/"+v.ID+"/sync", nil, cookie, csrf)
	if w.Code != 409 {
		t.Fatal("revoked zone allowed resync")
	}
}

func TestDeleteRevalidatesManagedDNSAndRetries(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	zone := Zone{ID: "zone", Name: "example.com"}
	dns := &fakeDNS{zones: []Zone{zone}}
	s.factory = func(a Account) DNS { return dns }
	next := copyState(s.store.state)
	next.Accounts = []Account{{ID: "acct", Provider: "cloudflare", Sealed: s.store.seal("acct", "private")}}
	site := Site{ID: "id", Domain: "go.example.com", Zone: zone, AccountID: "acct", Managed: []dnsBinding{{"ipv4", "A", "203.0.113.5"}, {"ipv6", "AAAA", "2001:db8::1"}}}
	next.Sites = []Site{site}
	if err := s.store.save(next); err != nil {
		t.Fatal(err)
	}
	original := []record{{ID: "ipv4", Name: site.Domain, Type: "A", Value: "203.0.113.5"}, {ID: "ipv6", Name: site.Domain, Type: "AAAA", Value: "2001:db8::1"}, {ID: "txt", Name: site.Domain, Type: "TXT", Value: "keep"}, {ID: "other", Type: "A", Name: "other.example.com", Value: "203.0.113.5"}}
	remove := func() int {
		w, _ := verifiedCall(t, s, "POST", "/api/batch", map[string]any{"ids": []string{"id"}, "action": "delete"}, cookie, csrf)
		return w.Code
	}
	for _, change := range []func(*record){func(r *record) { r.ID = "replacement" }, func(r *record) { r.Value = "2001:db8::2" }, func(r *record) { r.Line = "custom" }, func(r *record) { r.Proxied = true }, func(r *record) { r.Name = "changed.example.com" }} {
		dns.records = slices.Clone(original)
		change(&dns.records[1])
		if remove() != 409 || len(dns.records) != 4 || len(s.store.state.Sites) != 1 {
			t.Fatal("changed records were not protected")
		}
	}
	dns.records = slices.Clone(original)
	dns.fail = true
	if remove() != 409 || len(s.store.state.Sites) != 1 {
		t.Fatal("provider failure dropped local site")
	}
	dns.fail = false
	dns.records = dns.records[1:]
	if remove() != 200 || len(s.store.state.Sites) != 0 || !slices.Equal(dns.records, original[2:]) {
		t.Fatal("partial retry failed or unrelated DNS changed", dns.records)
	}
}
func TestCleanupRequiresFreshExplicitLegacyRecordIDs(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	dns := &fakeDNS{zones: []Zone{{ID: "zone", Name: "example.com"}}, records: []record{{ID: "r", Name: "old.example.com", Type: "A", Value: "203.0.113.1"}}}
	s.factory = func(a Account) DNS { return dns }
	next := copyState(s.store.state)
	next.Settings.IPv4 = "203.0.113.1"
	next.Accounts = []Account{{ID: "acct", Provider: "cloudflare", Sealed: s.store.seal("acct", "private")}}
	if err := s.store.save(next); err != nil {
		t.Fatal(err)
	}
	w, preview := verifiedCall(t, s, "POST", "/api/accounts/acct/cleanup", map[string]string{"domain": "old.example.com"}, cookie, csrf)
	if w.Code != 200 || len(dns.records) != 1 {
		t.Fatal("preview changed record")
	}
	dns.records[0].ID = "other"
	w, _ = verifiedCall(t, s, "POST", "/api/accounts/acct/cleanup", preview, cookie, csrf)
	if w.Code != 409 || len(dns.records) != 1 {
		t.Fatal("stale confirmation accepted")
	}
	dns.records[0].ID = "r"
	w, _ = verifiedCall(t, s, "POST", "/api/accounts/acct/cleanup", preview, cookie, csrf)
	if w.Code != 200 || len(dns.records) != 0 {
		t.Fatal("explicit cleanup failed")
	}
}
func TestProviderDeleteUsesExactRecord(t *testing.T) {
	for _, kind := range []string{"cloudflare", "dnspod"} {
		p := &provider{kind: kind, secret: "token", client: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			body := `{"success":true,"result":{"id":"123"}}`
			if kind == "cloudflare" {
				if req.Method != "DELETE" || req.URL.String() != "https://api.cloudflare.com/client/v4/zones/zone/dns_records/123" {
					t.Fatal(req.URL)
				}
			} else {
				if req.Method != "POST" || req.URL.String() != "https://dnsapi.cn/Record.Remove" || req.FormValue("domain_id") != "zone" || req.FormValue("record_id") != "123" {
					t.Fatal("wrong DNSPod request")
				}
				body = `{"status":{"code":"1"}}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
		})}}
		if err := p.Delete(context.Background(), Zone{ID: "zone"}, record{ID: "123", Type: "A"}); err != nil {
			t.Fatal(err)
		}
	}
}
func TestStandaloneGatewayRoutesAndOnDemandTLS(t *testing.T) {
	opts := Options{DataDir: t.TempDir(), AdminListen: "127.0.0.1:8080", HTTPPort: 80, HTTPSPort: 443, Email: "test@example.org"}
	for _, admin := range []string{"", "console.example.org"} {
		opts.AdminDomain = admin
		raw, err := runtimeConfig(opts, state{Password: "set"})
		if err != nil {
			t.Fatal(err)
		}
		var cfg caddy.Config
		if err = json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if err = caddy.Validate(&cfg); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{`"module":"gateway"`, `"handler":"gateway"`, `"handler":"rate_limit"`, `"on_demand":true`, `"module":"file_system"`} {
			if !strings.Contains(string(raw), key) {
				t.Fatalf("missing %s in %s", key, raw)
			}
		}
	}
}

func TestLegacySiteDeletionConfirmsRecordsWithoutRewriting(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	z := Zone{ID: "one", Name: "example.com"}
	dns := &fakeDNS{zones: []Zone{z}, records: []record{{ID: "r", Type: "A", Name: "old.example.com", Value: "203.0.113.2"}}}
	s.factory = func(a Account) DNS { return dns }
	next := copyState(s.store.state)
	next.Settings.IPv4 = "203.0.113.2"
	next.Accounts = []Account{{ID: "account", Provider: "cloudflare", Sealed: s.store.seal("account", "private")}}
	next.Sites = []Site{{Domain: "old.example.com", AccountID: "account", Zone: z, ID: "legacy", Target: "https://target.example.net", SyncedAt: "2026-01-01T00:00:00Z", Enabled: true, DNSStatus: "ready"}}
	if err := s.store.save(next); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"action": "preview-delete", "ids": []string{"legacy"}}
	w, observed := verifiedCall(t, s, "POST", "/api/batch", input, cookie, csrf)
	if w.Code != 200 || len(dns.records) != 1 || len(dns.writes) != 0 {
		t.Fatal("preview changed DNS", w.Body.String())
	}
	input["action"] = "delete"
	input["confirmed"] = observed
	dns.records[0].ID = "new"
	w, _ = verifiedCall(t, s, "POST", "/api/batch", input, cookie, csrf)
	if w.Code != 409 || len(dns.records) != 1 || len(s.store.state.Sites) != 1 {
		t.Fatal("deleted replaced record")
	}
	dns.records[0].ID = "r"
	w, _ = verifiedCall(t, s, "POST", "/api/batch", input, cookie, csrf)
	if w.Code != 200 || len(dns.records) != 0 || len(s.store.state.Sites) != 0 || len(dns.writes) != 0 {
		t.Fatal("legacy cleanup incorrect", w.Body.String())
	}
}

func TestLocalGroupAndFallbackBackup(t *testing.T) {
	s, code := newTestServer(t)
	owner, csrf := setup(t, s, code)
	w, _ := call(t, s, "POST", "/api/groups", map[string]string{"action": "save", "name": "网站"}, owner, csrf)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	next := copyState(s.store.state)
	next.Accounts = []Account{{ID: "account", Name: "DNS", Provider: "cloudflare", Sealed: s.store.seal("account", "credential")}}
	site := Site{ID: "one", GroupID: next.Groups[0].ID, Domain: "go.example.com", AccountID: "account", Zone: Zone{"z", "example.com"}, Targets: []string{"https://one.test", "https://two.test"}, Fallback: Fallback{URLs: []string{"https://backup.test"}, Source: "example.com"}, Managed: []dnsBinding{{"old", "A", "203.0.113.1"}}, Enabled: true, DNSStatus: "ready"}
	other := Site{ID: "two", Domain: "example.com", Zone: site.Zone, AccountID: "account", Target: "https://legacy.example.net", Enabled: true, DNSStatus: "ready"}
	next.Sites = []Site{site, other}
	if err := s.store.save(next); err != nil {
		t.Fatal(err)
	}
	if w, _ = verifiedCall(t, s, "DELETE", "/api/sites/two", nil, owner, csrf); w.Code != 409 {
		t.Fatal("removed fallback source")
	}
	raw, err := s.exportBackup("a-test-backup-password")
	if err != nil {
		t.Fatal(err)
	}
	target, targetCode := newTestServer(t)
	setup(t, target, targetCode)
	if err = target.restoreBackup(raw, "a-test-backup-password"); err != nil {
		t.Fatal(err)
	}
	result := target.store.state
	got := result.Sites[0]
	if !slices.Equal(got.Targets, site.Targets) || got.Fallback.Source != other.Domain || got.Fallback.URLs[0] != site.Fallback.URLs[0] || got.GroupID != result.Groups[0].ID || len(got.Managed) != 0 || got.DNSStatus != "pending" || result.Sites[1].Targets[0] != other.Target {
		t.Fatal("backup lost settings or activated old DNS")
	}
	next.Sites[1].Fallback.Source = site.Domain
	if err = validateReferences(next); err == nil {
		t.Fatal("accepted cyclic fallback")
	}
}

func TestApexNameserversAreNotSubdomainDelegations(t *testing.T) {
	site := Site{Domain: "example.com", Zone: Zone{ID: "z", Name: "example.com"}}
	plan, err := planRecords(site, Settings{IPv4: "203.0.113.1"}, []record{{Type: "NS", Name: site.Domain, Value: "dns.example.org"}})
	if err != nil || len(plan) != 1 || plan[0].Type != "A" {
		t.Fatal(plan, err)
	}
	site.Domain = "go.example.com"
	if _, err := planRecords(site, Settings{IPv4: "203.0.113.1"}, []record{{Type: "NS", Name: site.Domain, Value: "dns.example.org"}}); err == nil {
		t.Fatal("delegated subdomain must not be overwritten")
	}
}
