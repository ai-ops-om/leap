package standalone

import (
	"bytes"
	"fmt"
	bolt "go.etcd.io/bbolt"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestBatchTargetsAndHistory(t *testing.T) {
	s, code := newTestServer(t)
	cookie, csrf := setup(t, s, code)
	dnsFixture(t, s, 2)
	s.factory = func(Account) DNS { t.Fatal("unexpected DNS write"); return nil }
	get := func(path string) map[string]any {
		t.Helper()
		w, v := call(t, s, "GET", "/api/"+path, nil, cookie, "")
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		return v
	}
	before := copyState(s.store.state)
	in := map[string]any{"ids": []string{"0", "1"}, "action": "targets", "mode": "replace", "targets": []string{"https://host1.example.org/"}, "revision": get("state")["revision"]}
	save := func(status int) {
		t.Helper()
		w, _ := verifiedCall(t, s, "POST", "/api/batch", in, cookie, csrf)
		if w.Code != status {
			t.Fatalf("want %d: %d %s", status, w.Code, w.Body.String())
		}
	}
	save(400)
	if !slices.Equal(s.store.state.Sites[0].Targets, before.Sites[0].Targets) {
		t.Fatal("partial update")
	}
	in["targets"] = []string{"new.example.org", "new.example.org"}
	if w, _ := call(t, s, "POST", "/api/batch", in, cookie, csrf); w.Code != 428 {
		t.Fatal("batch reauth missing")
	}
	save(200)
	save(409)
	for _, v := range s.store.state.Sites {
		if !slices.Equal(v.Targets, []string{"https://new.example.org"}) {
			t.Fatal(v.Targets)
		}
	}
	path := "sites/0/history"
	version := get(path)
	rows := version["versions"].([]any)
	if len(rows) != 1 {
		t.Fatal("unexpected history size")
	}
	roll := map[string]any{"id": rows[0].(map[string]any)["id"], "revision": version["revision"]}
	if w, _ := call(t, s, "POST", "/api/"+path, roll, cookie, csrf); w.Code != http.StatusPreconditionRequired {
		t.Fatal("rollback without reauth")
	}
	if w, _ := verifiedCall(t, s, "POST", "/api/"+path, roll, cookie, csrf); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w, _ := verifiedCall(t, s, "POST", "/api/"+path, roll, cookie, csrf); w.Code != 409 {
		t.Fatal("stale request accepted")
	}
	if !slices.Equal(s.store.state.Sites[0].Targets, before.Sites[0].Targets) || len(get(path)["versions"].([]any)) != 2 {
		t.Fatal("rollback not reversible")
	}
	in["revision"] = get("state")["revision"]
	in["mode"] = "append"
	save(200)
	if !slices.Equal(s.store.state.Sites[0].Targets, append(slices.Clone(before.Sites[0].Targets), "https://new.example.org")) {
		t.Fatal("lost target order")
	}
	for i := range historyLimit + 3 {
		v := s.store.state.Sites[0]
		v.Targets = []string{fmt.Sprintf("https://target.example/%d?private=value", i)}
		if err := s.updateSite(v); err != nil {
			t.Fatal(err)
		}
	}
	if len(get(path)["versions"].([]any)) != historyLimit {
		t.Fatal("history not bounded")
	}
	if err := s.store.db.View(func(tx *bolt.Tx) error {
		if bytes.Contains(tx.Bucket(historyBucket).Get([]byte("0")), []byte("private=value")) {
			return fmt.Errorf("history not encrypted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHealthPersistence(t *testing.T) {
	dir := t.TempDir()
	opts := Options{AdminListen: "127.0.0.1:18080", DataDir: dir, HTTPPort: 18081, HTTPSPort: 18443, HTTPOnly: true}
	s, code, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.apply = func(state) error { return nil }
	setup(t, s, code)
	s.sec.Delivery.Options.Monitor = monitorOptions{Service: true, Disk: true}
	if err = s.saveSecurity(s.sec); err != nil {
		t.Fatal(err)
	}
	s.watch.Active = true
	s.condition("disk", "", "数据盘可用空间不足 10%")
	s.saveMonitor()
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, _, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if s.watch.Issues["disk/"] == "" {
		t.Fatal("lost incident")
	}
	s.apply = func(state) error { return nil }
	if err = s.StartGateway(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range s.logs.service.recent() {
		if e.Logger == "monitor" && bytes.Contains([]byte(e.Message), []byte("未正常退出")) {
			found = true
		}
	}
	if !found {
		t.Fatal("missing unclean shutdown event")
	}
	s, _, err = New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.watch.Active {
		t.Fatal("normal shutdown marked as crash")
	}
	if s.watch.Day == time.Now().In(backupZone).Format("2006-01-02") {
		t.Fatal("sent a report while disabled")
	}
}
