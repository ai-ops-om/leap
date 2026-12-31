package standalone

import (
	"os"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ai-ops-om/leap/gateway"
	"github.com/prometheus/procfs"
)

const (
	monitorInterval = 5 * time.Second
	monitorWindow   = int(time.Minute / monitorInterval)
	monitorHistory  = 5 * monitorWindow
)

// Count completed gateway requests independently of the console's 500 log rows.
type requestCounts struct {
	requests, serverErrors uint64
	elapsed                time.Duration
}

type processReading struct {
	at               time.Time
	cpu              time.Duration
	resident         uint64
	heap             uint64
	goroutines       int
	connections      int64
	upload, download *float64
	requestCounts
}

type servicePoint struct {
	At          time.Time `json:"at"`
	CPU         *float64  `json:"cpu_percent"`
	Resident    uint64    `json:"resident_bytes,omitempty"`
	Heap        uint64    `json:"heap_bytes"`
	Goroutines  int       `json:"goroutines"`
	Connections int64     `json:"tcp_connections"`
	Upload      *float64  `json:"upload_bytes_per_second"`
	Download    *float64  `json:"download_bytes_per_second"`
	Rate        float64   `json:"requests_per_second"`
	Latency     *float64  `json:"mean_ms"`
	Errors      uint64    `json:"errors_5xx"`
}

type serviceSnapshot struct {
	Disk     *diskUsage     `json:"disk"`
	Network  *networkUsage  `json:"network"`
	Started  time.Time      `json:"started"`
	Uptime   int64          `json:"uptime_seconds"`
	Requests uint64         `json:"requests"`
	Points   []servicePoint `json:"points"`
}

type serviceMonitor struct {
	admin              gateway.TCPGauge
	gatewayConnections func() int64
	dataDir            string
	disk               *diskUsage
	previous           procfs.NetDev
	network            networkUsage
	mu                 sync.Mutex
	started            time.Time
	counts             requestCounts
	samples            []processReading
	stop, done         chan struct{}
}

func newServiceMonitor(dataDir string) *serviceMonitor {
	m := &serviceMonitor{dataDir: dataDir, started: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	m.sample()
	go func() {
		defer close(m.done)
		timer := time.NewTicker(monitorInterval)
		defer timer.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-timer.C:
				m.sample()
			}
		}
	}()
	return m
}

func (m *serviceMonitor) close() { close(m.stop); <-m.done }

func (m *serviceMonitor) record(status int, duration time.Duration) {
	m.mu.Lock()
	m.counts.requests++
	m.counts.elapsed += duration
	if status >= 500 && status < 600 {
		m.counts.serverErrors++
	}
	m.mu.Unlock()
}

func (m *serviceMonitor) sample() {
	var usage syscall.Rusage
	r := processReading{at: time.Now(), cpu: -1, goroutines: runtime.NumGoroutine()}
	if syscall.Getrusage(syscall.RUSAGE_SELF, &usage) == nil {
		r.cpu = time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
	}
	mem := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(mem)
	r.heap = mem[0].Value.Uint64()
	// Linux reports the current resident set in pages. Maxrss would be a peak.
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		if fields := strings.Fields(string(raw)); len(fields) > 1 {
			pages, _ := strconv.ParseUint(fields[1], 10, 64)
			r.resident = pages * uint64(os.Getpagesize())
		}
	}
	interfaces := readInterfaces()
	disk := dataVolume(m.dataDir)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disk = disk
	r.connections = m.admin.Count()
	if m.gatewayConnections != nil {
		r.connections += m.gatewayConnections()
	}
	m.sampleNetwork(&r, interfaces)
	r.requestCounts = m.counts
	m.appendSample(r)
}

func (m *serviceMonitor) sampleNetwork(r *processReading, interfaces procfs.NetDev) {
	diff, valid := networkDelta(m.previous, interfaces)
	m.previous = interfaces
	if !valid || len(m.samples) == 0 {
		return
	}
	seconds := r.at.Sub(m.samples[len(m.samples)-1].at).Seconds()
	if seconds <= 0 {
		return
	}
	m.network.Sent += diff.Sent
	m.network.Received += diff.Received
	up, down := float64(diff.Sent)/seconds, float64(diff.Received)/seconds
	r.upload = &up
	r.download = &down
}

func (m *serviceMonitor) appendSample(r processReading) {
	// An extra minute of baselines lets the oldest chart point use a full window.
	if len(m.samples) == monitorHistory+monitorWindow {
		copy(m.samples, m.samples[1:])
		m.samples = m.samples[:len(m.samples)-1]
	}
	m.samples = append(m.samples, r)
}

func (m *serviceMonitor) snapshot() serviceSnapshot {
	m.mu.Lock()
	samples := append([]processReading(nil), m.samples...)
	out := serviceSnapshot{Disk: m.disk, Started: m.started.UTC()}
	if len(m.previous) > 0 {
		network := m.network
		out.Network = &network
	}
	m.mu.Unlock()
	last := samples[len(samples)-1]
	out.Uptime = int64(last.at.Sub(m.started) / time.Second)
	out.Requests = last.requests
	out.Points = make([]servicePoint, 0, monitorHistory)
	for i := max(0, len(samples)-monitorHistory); i < len(samples); i++ {
		r := samples[i]
		p := servicePoint{At: r.at.UTC(), Heap: r.heap, Resident: r.resident, Goroutines: r.goroutines,
			Connections: r.connections, Upload: r.upload, Download: r.download}
		if i > 0 {
			prev := samples[i-1]
			if d := r.at.Sub(prev.at); d > 0 && prev.cpu >= 0 && r.cpu >= prev.cpu {
				// 100% is one fully occupied CPU core.
				pct := 100 * float64(r.cpu-prev.cpu) / float64(d)
				p.CPU = &pct
			}
		}
		base := samples[max(0, i-monitorWindow)]
		count := r.requests - base.requests
		p.Errors = r.serverErrors - base.serverErrors
		if seconds := r.at.Sub(base.at).Seconds(); seconds > 0 {
			p.Rate = float64(count) / seconds
		}
		if count > 0 {
			mean := float64(r.elapsed-base.elapsed) / float64(time.Millisecond) / float64(count)
			p.Latency = &mean
		}
		out.Points = append(out.Points, p)
	}
	return out
}
