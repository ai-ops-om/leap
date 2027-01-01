package standalone

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	bolt "go.etcd.io/bbolt"
)

const logCapacity = 500

type logEntry struct {
	ID       uint64    `json:"id"`
	Time     time.Time `json:"time"`
	Level    string    `json:"level,omitempty"`
	Logger   string    `json:"logger,omitempty"`
	Message  string    `json:"message,omitempty"`
	Host     string    `json:"host,omitempty"`
	Method   string    `json:"method,omitempty"`
	Path     string    `json:"path,omitempty"`
	IP       string    `json:"ip,omitempty"`
	Status   int       `json:"status,omitempty"`
	Duration float64   `json:"duration,omitempty"`
}

type logRing struct {
	mu      sync.Mutex
	count   uint64
	entries [logCapacity]logEntry
}

func (r *logRing) add(e logEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.ID = r.count + 1
	e.Time = time.Now().UTC()
	r.entries[r.count%logCapacity] = e
	r.count++
}

func (r *logRing) recent() []logEntry {
	return r.after(0)
}

func (r *logRing) after(id uint64) []logEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id >= r.count {
		return []logEntry{}
	}
	n := min(r.count-id, logCapacity)
	out := make([]logEntry, 0, n)
	for i := uint64(0); i < n; i++ {
		if e := r.entries[(r.count-1-i)%logCapacity]; e.ID > id {
			out = append(out, e)
		}
	}
	return out
}

type localLogs struct {
 rules atomic.Pointer[adminRules]
	tls               chan tlsEvent
	denied            atomic.Uint64
	monitor           *serviceMonitor
	certs             *certificateCache
	key               string
	service, requests logRing
	stop              chan struct{}
	done              chan error
}

const requestBucket = "request_logs"

// Mirror the in-memory slots, overwriting the oldest row at capacity. Only
// the filtered logEntry reaches disk, never the original Caddy event.
func requestSlot(id uint64) []byte {
	return binary.BigEndian.AppendUint64(nil, (id-1)%logCapacity)
}

func (l *localLogs) startHistory(db *bolt.DB) error {
	r := &l.requests
	err := db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(requestBucket))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, raw []byte) error {
			var e logEntry
			if json.Unmarshal(raw, &e) == nil && e.ID != 0 && len(k) == 8 && binary.BigEndian.Uint64(k) == (e.ID-1)%logCapacity {
				r.entries[(e.ID-1)%logCapacity] = e
				r.count = max(r.count, e.ID)
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	l.stop, l.done = make(chan struct{}), make(chan error)
	go func(saved uint64) {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				var err error
				saved, err = r.flush(db, saved)
				if err != nil {
					log.Print("请求日志写入失败，稍后重试")
					l.service.add(logEntry{Level: "error", Logger: "logs", Message: "请求日志写入失败，请检查磁盘空间"})
				}
			case <-l.stop:
				_, err := r.flush(db, saved)
				if err != nil {
					log.Printf("退出时请求日志未保存：%v", err)
				}
				l.done <- err
				return
			}
		}
	}(r.count)
	return nil
}

// Take a snapshot under the ring lock, then let requests continue while the
// single background writer commits the batch. A failed batch stays pending.
func (r *logRing) flush(db *bolt.DB, saved uint64) (uint64, error) {
	rows := r.after(saved)
	if len(rows) == 0 {
		return saved, nil
	}
	err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(requestBucket))
		if err != nil {
			return err
		}
		for _, row := range rows {
			raw, err := json.Marshal(row)
			if err != nil {
				return err
			}
			if err = b.Put(requestSlot(row.ID), raw); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return saved, err
	}
	return rows[0].ID, nil
}

// Caddy opens writers from JSON. Bind each one to its owning server across
// configuration reloads, keeping unrelated instances and test runs separate.
var logDestinations sync.Map

type consoleWriter struct {
	Instance string `json:"instance"`
}

func init() { caddy.RegisterModule(consoleWriter{}) }
func (consoleWriter) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "caddy.logging.writers.site_console", New: func() caddy.Module { return new(consoleWriter) }}
}

func (consoleWriter) String() string      { return "site console" }
func (w consoleWriter) WriterKey() string { return "site-console:" + w.Instance }
func (w consoleWriter) OpenWriter() (io.WriteCloser, error) {
	if sink, ok := logDestinations.Load(w.Instance); ok {
		return sink.(*localLogs), nil
	}
	return nil, errors.New("no local console log destination")
}

func (l *localLogs) Close() error { return nil }

func short(v string, maxBytes int) string {
	if len(v) > maxBytes {
		v = strings.ToValidUTF8(v[:maxBytes], "") + "…"
	}
	return strings.Clone(v)
}

// Decode only fields shown by the console. Do not retain raw Caddy JSON,
// request headers, response headers, bodies, query strings or stack traces.
func (l *localLogs) Write(p []byte) (int, error) {
	var event struct {
		Level, Logger, Msg, Identifier, Domain string
		Status                                 int
		Duration                               float64
		Request                                struct {
			Host, Method, URI string
			IP                string `json:"remote_ip"`
		}
	}
	if json.Unmarshal(p, &event) != nil {
		return len(p), nil
	}
	if strings.HasPrefix(event.Logger, "http.log.access") {
		req := event.Request
		path, _, _ := strings.Cut(req.URI, "?")
		if l.monitor != nil && path != "/health" && path != "/livez" && path != "/readyz" {
			l.monitor.record(event.Status, time.Duration(event.Duration*float64(time.Second)))
		}
		l.requests.add(logEntry{Method: short(req.Method, 16), Host: short(req.Host, 260), Path: short(path, 512), IP: short(req.IP, 64), Status: event.Status, Duration: event.Duration * 1000})
	} else {
		if l.certs != nil && (event.Logger == "tls.obtain" || event.Logger == "tls.renew") {
			l.certs.revision.Add(1)
			if event.Identifier != "" && (event.Level == "error" || event.Msg == "certificate obtained successfully" || event.Msg == "certificate renewed successfully") {
				msg := ""
				if event.Level == "error" {
					msg = "签发失败"
					if event.Logger == "tls.renew" {
						msg = "续签失败"
					}
				}
				select {
				case l.tls <- tlsEvent{event.Identifier, msg}:
				default:
				}
			}
		}
		host := event.Identifier
		if host == "" {
			host = event.Domain
		}
		msg := event.Msg
		if event.Request.URI != "" {
			msg = http.StatusText(event.Status)
			if msg == "" {
				msg = "HTTP 请求处理异常"
			}
		}
		l.service.add(logEntry{Level: short(event.Level, 12), Logger: short(event.Logger, 80), Message: short(msg, 512), Host: short(host, 260)})
	}
	return len(p), nil
}

func (l *localLogs) attach(raw []byte) ([]byte, error) {
	var config map[string]json.RawMessage
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	var logging struct {
		Logs map[string]json.RawMessage `json:"logs"`
	}
	if data := config["logging"]; data != nil {
		if err := json.Unmarshal(data, &logging); err != nil {
			return nil, err
		}
	}
	if logging.Logs == nil {
		logging.Logs = map[string]json.RawMessage{}
	}
	logging.Logs["site_console"], _ = json.Marshal(map[string]any{"writer": map[string]string{"output": "site_console", "instance": l.key}, "encoder": map[string]string{"format": "json"}, "level": "INFO"})
	config["logging"], _ = json.Marshal(logging)
	return json.Marshal(config)
}

func (s *Server) logsAPI(w http.ResponseWriter, r *http.Request) {
	var ring *logRing
	q := r.URL.Query()
	switch q.Get("kind") {
	case "service":
		ring = &s.logs.service
	case "requests":
		ring = &s.logs.requests
	default:
		writeError(w, 400, "请选择日志类型")
		return
	}
	after, err := strconv.ParseUint(q.Get("after"), 10, 64)
	reset := err != nil || q.Get("stream") != s.logs.key
	if reset {
		after = 0
	}
	entries := ring.after(after)
	writeJSON(w, 200, map[string]any{"entries": entries, "stream": s.logs.key, "reset": reset, "limit": logCapacity})
}
