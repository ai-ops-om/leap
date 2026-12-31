package standalone

import (
	"errors"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var validEntry = regexp.MustCompile(`^/[a-zA-Z0-9_-]{6,64}$`)

// Mount the entire console, including the API and static assets, below the
// configured prefix. The entry is an extra gate, never an authentication token.
func (s *Server) adminEntry(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		entry := s.sec.Entry
		cfg := s.options.adminConfig(s.store.state)
		// Old keep-alive connections can remain open after the listener changes.
		denied := s.store.state.AdminHTTPS.LocalOnly && !loopbackPeer(r)
		if cfg.Stealth && !loopbackPeer(r) && !slices.Contains(strings.Fields(cfg.AllowedIPs), s.clientIP(r)) {
			denied = true
		}
		s.mu.Unlock()
		if denied {
			s.logs.denied.Add(1)
			panic(http.ErrAbortHandler)
		}
		if entry == "" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// The original systemd update worker checks this exact loopback URL.
		// Never return session data or the admin domain on this exception.
		if r.Method == "GET" && r.URL.Path == "/api/status" && r.Header.Get("X-Forwarded-For") == "" {
			peer, _, _ := net.SplitHostPort(r.RemoteAddr)
			host, _, _ := net.SplitHostPort(r.Host)
			if net.ParseIP(peer).IsLoopback() && net.ParseIP(host).IsLoopback() {
				writeJSON(w, 200, map[string]bool{"setup_required": false})
				return
			}
		}
		if r.URL.Path == entry && (r.Method == "GET" || r.Method == "HEAD") {
			http.Redirect(w, r, entry+"/", http.StatusFound)
			return
		}
		rest, match := strings.CutPrefix(r.URL.Path, entry)
		allowed := rest == "/" || rest == "/favicon.svg" || strings.HasPrefix(rest, "/bundle/") || strings.HasPrefix(rest, "/api/")
		if !match || !allowed || path.Clean(rest) != rest {
			// 303 changes form submissions to GET and never copies the supplied URL.
			w.Header().Set("Location", "http://127.0.0.1/")
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		http.StripPrefix(entry, next).ServeHTTP(w, r)
	})
}

func (s *Server) setEntry(w http.ResponseWriter, r *http.Request, current session) {
	var in struct {
		credentials
		Path string `json:"path"`
	}
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodDelete {
		in.Path = ""
	} else if !validEntry.MatchString(in.Path) || in.Path == "/bundle" {
		writeError(w, 400, "请输入 / 开头的单段路径，使用 6 至 64 位字母、数字、下划线或短横线")
		return
	}
	if !s.reauth(w, r, in.credentials) {
		return
	}
	next := s.sec
	next.Entry = in.Path
	if err := s.saveSecurity(next); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	for id, v := range s.sessions {
		if v.ID != current.ID {
			delete(s.sessions, id)
		}
	}
	writeJSON(w, 200, map[string]string{"path": next.Entry + "/"})
}

// ShowEntry runs offline so the database stays locked to one process.
func ShowEntry(dir string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, "gateway.db")); err != nil {
		return "", errors.New("未找到本机数据库，请检查 --data-dir")
	}
	store, err := openStore(dir)
	if err != nil {
		return "", err
	}
	defer store.db.Close()
	s := &Server{store: store}
	if err = s.readSecurity(); err != nil {
		return "", err
	}
	return s.sec.Entry + "/", nil
}
