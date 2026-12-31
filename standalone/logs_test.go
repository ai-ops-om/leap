package standalone

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestRequestLogsAcrossUpgrade(t *testing.T) {
	opts := Options{DataDir: t.TempDir(), AdminListen: "127.0.0.1:18080", HTTPPort: 18081, HTTPSPort: 18443, HTTPOnly: true}
	start := func(version string) (*Server, string) {
		t.Helper()
		opts.Version = version
		s, code, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		s.apply = func(state) error { return nil }
		return s, code
	}
	first, code := start("v1.0.0")
	setup(t, first, code)
	first.logs.Write([]byte(`{"logger":"tls","msg":"test service event"}`))
	for i := 1; i <= logCapacity+12; i++ {
		first.logs.Write(fmt.Appendf(nil, `{"logger":"http.log.access.example","request":{"method":"GET","uri":"/page/%d?token=private-query","remote_ip":"192.0.2.11","host":"example.org","headers":{"Authorization":["private-header"]},"body":"private-body"},"duration":0.012,"status":200}`, i))
	}
	before := first.logs.requests.recent()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, _ := start("v1.0.1")
	if len(second.logs.service.recent()) != 0 {
		t.Fatal("service events from previous process were retained")
	}
	if second.logs.monitor.snapshot().Requests != 0 {
		t.Fatal("history was counted as new traffic")
	}
	if w, _ := call(t, second, "GET", "/api/logs?kind=requests", nil, nil, ""); w.Code != 401 {
		t.Fatal("logs accessible without login")
	}
	login, _ := call(t, second, "POST", "/api/login", map[string]string{"password": ownerPass}, nil, "")
	if login.Code != 200 {
		t.Fatal("login after upgrade")
	}
	w, _ := call(t, second, "GET", "/api/logs?kind=requests", nil, login.Result().Cookies()[0], "")
	var out struct {
		Entries []logEntry
		Limit   int
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Limit != logCapacity || len(out.Entries) != logCapacity || !reflect.DeepEqual(out.Entries, before) {
		t.Fatal("upgraded history changed order, timestamps or values")
	}
	if out.Entries[0].Path != "/page/512" || out.Entries[logCapacity-1].ID != 13 {
		t.Fatal("ring did not roll over")
	}
	second.logs.Write([]byte(`{"logger":"http.log.access","request":{"uri":"/new"},"status":201}`))
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}

	third, _ := start("v1.0.1")
	defer third.Close()
	rows := third.logs.requests.recent()
	if len(rows) != logCapacity || rows[0].ID != logCapacity+13 || rows[0].Path != "/new" || rows[1] != before[0] || rows[logCapacity-1].ID != 14 {
		t.Fatal("ID continuation or eviction failed")
	}
	err := third.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(requestBucket))
		if b == nil || b.Stats().KeyN != logCapacity {
			return fmt.Errorf("unexpected disk history size")
		}
		return b.ForEach(func(_, raw []byte) error {
			if bytes.Contains(raw, []byte("private-")) {
				return fmt.Errorf("sensitive fields in persisted log")
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRequestLogPeriodicWrite(t *testing.T) {
	s, _ := newTestServer(t)
	s.logs.Write([]byte(`{"logger":"http.log.access","request":{"uri":"/periodic"}}`))
	// A Caddy reload closes the logging sink without shutting down the owner.
	s.logs.Close()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		var found bool
		if err := s.store.db.View(func(tx *bolt.Tx) error {
			if b := tx.Bucket([]byte(requestBucket)); b != nil {
				found = bytes.Contains(b.Get(requestSlot(1)), []byte("/periodic"))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if found {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("requests were not written before shutdown")
}
