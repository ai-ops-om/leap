package standalone

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestServiceMetricsWindow(t *testing.T) {
	now := time.Unix(1800000000, 0)
	m := &serviceMonitor{started: now}
	m.appendSample(processReading{at: now})
	first := m.snapshot().Points[0]
	if first.CPU != nil || first.Latency != nil || first.Rate != 0 {
		t.Fatal("idle samples should not invent values")
	}
	for i := 1; i <= 100; i++ {
		m.appendSample(processReading{at: now.Add(time.Duration(i) * monitorInterval), cpu: time.Duration(i) * 7500 * time.Millisecond,
			requestCounts: requestCounts{requests: uint64(i * 10), serverErrors: uint64(i), elapsed: time.Duration(i) * 25 * time.Millisecond}})
	}
	data := m.snapshot()
	if len(data.Points) != 60 || data.Uptime != 500 || data.Requests != 1000 || !data.Points[0].At.Equal(now.Add(205*time.Second)) {
		t.Fatal("unexpected sample window")
	}
	for _, p := range data.Points {
		if p.CPU == nil || *p.CPU != 150 || p.Rate != 2 || p.Errors != 12 || p.Latency == nil || *p.Latency != 2.5 {
			t.Fatalf("incorrect service metrics %+v", p)
		}
	}
}

func TestServiceCountersAndAccess(t *testing.T) {
	s, code := newTestServer(t)
	const endpoint = "/api/service-metrics"
	if w, _ := call(t, s, "GET", endpoint, nil, nil, ""); w.Code != 401 {
		t.Fatal("anonymous access")
	}
	cookie, csrf := setup(t, s, code)
	for _, path := range []string{"/health", "/livez", "/readyz"} {
		s.logs.Write([]byte(`{"logger":"http.log.access","request":{"uri":"` + path + `?check=1"},"status":503}`))
	}
	s.logs.Write([]byte(`{"logger":"tls","msg":"internal"}`))
	for range logCapacity + 25 {
		s.logs.Write([]byte(`{"logger":"http.log.access","request":{"uri":"/sample?token=private"},"duration":0.005,"status":404}`))
	}
	s.logs.Write([]byte(`{"logger":"http.log.access.leap","status":502,"duration":0.005}`))
	s.logs.monitor.sample()
	w, _ := call(t, s, "GET", endpoint, nil, cookie, csrf)
	var data serviceSnapshot
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil || strings.Contains(w.Body.String(), "private") || len(data.Points) < 2 {
		t.Fatal("unexpected metrics response")
	}
	p := data.Points[len(data.Points)-1]
	if data.Requests != logCapacity+26 || p.Errors != 1 || p.Latency == nil || *p.Latency != 5 || p.Goroutines < 1 || p.Heap == 0 || p.CPU == nil {
		t.Fatalf("incorrect counters after log eviction %+v", p)
	}
}
