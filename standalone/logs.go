package standalone

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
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
	r.mu.Lock()
	defer r.mu.Unlock()
	n := min(r.count, logCapacity)
	out := make([]logEntry, 0, n)
	for i := uint64(0); i < n; i++ {
		out = append(out, r.entries[(r.count-1-i)%logCapacity])
	}
	return out
}

type localLogs struct {
	monitor           *serviceMonitor
	key               string
	service, requests logRing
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
	var entries []logEntry
	switch r.URL.Query().Get("kind") {
	case "service":
		entries = s.logs.service.recent()
	case "requests":
		entries = s.logs.requests.recent()
	default:
		writeError(w, 400, "请选择日志类型")
		return
	}
	writeJSON(w, 200, map[string]any{"entries": entries, "limit": logCapacity})
}
