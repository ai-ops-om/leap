package standalone

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/prometheus/procfs"
)

func TestNetworkMeasurements(t *testing.T) {
	start := time.Unix(1800000000, 0)
	m := &serviceMonitor{started: start}
	sample := func(sec int, dev procfs.NetDev) processReading {
		r := processReading{at: start.Add(time.Duration(sec) * time.Second)}
		m.sampleNetwork(&r, dev)
		m.appendSample(r)
		return r
	}
	a := sample(0, procfs.NetDev{"eth0": {TxBytes: 1000, RxBytes: 4000}, "gone": {TxBytes: 100000}})
	if a.upload != nil || a.download != nil {
		t.Fatal("unexpected initial rates")
	}
	b := sample(4, procfs.NetDev{"eth0": {TxBytes: 2024, RxBytes: 8096}, "eth1": {TxBytes: 5000, RxBytes: 5000}})
	if b.upload == nil || b.download == nil || *b.upload != 256 || *b.download != 1024 {
		t.Fatal("incorrect upload/download rates")
	}
	c := sample(10, procfs.NetDev{"eth0": {TxBytes: 1, RxBytes: 1}, "eth1": {TxBytes: 5300, RxBytes: 5600}})
	if *c.upload != 50 || *c.download != 100 {
		t.Fatal("counter reset changed other interface rates")
	}
	s := m.snapshot()
	if s.Network == nil || s.Network.Sent != 1324 || s.Network.Received != 4696 {
		t.Fatal("cumulative traffic incorrect")
	}
	sample(15, nil)
	if m.snapshot().Network != nil {
		t.Fatal("failed reading reported as valid")
	}
	if sample(20, procfs.NetDev{"eth0": {TxBytes: 11000}}).upload != nil {
		t.Fatal("missing sample produced a spike")
	}
	if s.Network.Sent != 1324 {
		t.Fatal("snapshot changed after sampling")
	}
}

func TestDataVolume(t *testing.T) {
	dir := t.TempDir()
	d := dataVolume(dir)
	if d == nil || d.Total == 0 || d.Used > d.Total || d.Available > d.Total-d.Used {
		t.Fatalf("bad partition usage: %+v", d)
	}
	if dataVolume(filepath.Join(dir, "not-mounted")) != nil {
		t.Fatal("unknown filesystem represented as zero usage")
	}
}

func TestLiveTCPConnections(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	gatewayAddr := l.Addr().String()
	l.Close()
	s, _ := newTestServer(t)
	s.options.HTTPPort = port
	s.apply = s.applyGateway
	if err = s.StartGateway(); err != nil {
		t.Fatal(err)
	}
	defer caddy.Stop()
	console := httptest.NewUnstartedServer(s.Handler())
	console.Config.ConnState = s.AdminConnState
	console.Start()
	defer console.Close()
	waitCount := func(want int64) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			s.logs.monitor.sample()
			points := s.logs.monitor.snapshot().Points
			got := points[len(points)-1].Connections
			if got == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected %d open connections, got %d", want, got)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitCount(0)
	for _, addr := range []string{gatewayAddr, console.Listener.Addr().String()} {
		c, e := net.DialTimeout("tcp", addr, 2*time.Second)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		waitCount(1)
		c.Close()
		waitCount(0)
	}
	// Two HTTP requests on one persistent connection are still one connection.
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 2 * time.Second}
	for range 2 {
		resp, e := client.Head("http://" + gatewayAddr + "/health")
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		waitCount(1)
	}
	transport.CloseIdleConnections()
	waitCount(0)
}
