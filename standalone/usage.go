package standalone

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
)

type failure struct {
	At   time.Time `json:"at"`
	IP   string    `json:"ip"`
	URLs []string  `json:"urls"`
}

type hour struct {
	Start           int64
	Visits, Reports int64
}

type history struct {
	Hours  [24]hour
	Recent []failure
}

type usage struct {
	Visits  int64     `json:"visits"`
	Reports int64     `json:"reports"`
	Recent  []failure `json:"recent,omitempty"`
}

// Keep database writes off the request path. Persist only changed hosts.
type siteStats struct {
	mu         sync.Mutex
	entries    map[string]*history
	dirty      map[string]bool
	db         *bolt.DB
	stop, done chan struct{}
	swept      int64
}

func newSiteStats(db *bolt.DB) *siteStats {
	st := &siteStats{db: db, entries: map[string]*history{}, dirty: map[string]bool{}, stop: make(chan struct{}), done: make(chan struct{})}
	_ = db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("usage"))
		if b == nil {
			return nil
		}
		return b.ForEach(func(key, raw []byte) error {
			var h history
			if json.Unmarshal(raw, &h) == nil {
				for _, row := range h.Hours {
					if row.Start > time.Now().Unix()/3600-24 {
						st.entries[string(key)] = &h
						break
					}
				}
			}
			if st.entries[string(key)] == nil {
				st.dirty[string(key)] = true
			}
			return nil
		})
	})
	go func() {
		defer close(st.done)
		timer := time.NewTicker(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				st.flush()
			case <-st.stop:
				st.flush()
				return
			}
		}
	}()
	return st
}

func (st *siteStats) close() { close(st.stop); <-st.done }
func (st *siteStats) flush() {
	st.mu.Lock()
	hourNow := time.Now().Unix() / 3600
	if hourNow != st.swept {
		st.swept = hourNow
		for domain, h := range st.entries {
			if !slices.ContainsFunc(h.Hours[:], func(v hour) bool { return v.Start > hourNow-24 }) {
				delete(st.entries, domain)
				st.dirty[domain] = true
			} else {
				for i, row := range h.Hours {
					if row.Start != 0 && row.Start <= hourNow-24 {
						h.Hours[i] = hour{}
						st.dirty[domain] = true
					}
				}
				n := len(h.Recent)
				h.Recent = slices.DeleteFunc(h.Recent, func(v failure) bool { return v.At.Unix()/3600 <= hourNow-24 })
				if n != len(h.Recent) {
					st.dirty[domain] = true
				}
			}
		}
	}
	snapshots := map[string]history{}
	writes := map[string][]byte{}
	for domain := range st.dirty {
		if h := st.entries[domain]; h != nil {
			snapshots[domain] = history{Hours: h.Hours, Recent: slices.Clone(h.Recent)}
		} else {
			writes[domain] = nil
		}
	}
	clear(st.dirty)
	st.mu.Unlock()
	for name, h := range snapshots {
		writes[name], _ = json.Marshal(h)
	}
	if len(writes) == 0 {
		return
	}
	if err := st.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("usage"))
		if err != nil {
			return err
		}
		for domain, raw := range writes {
			if raw == nil {
				err = b.Delete([]byte(domain))
			} else {
				err = b.Put([]byte(domain), raw)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		st.mu.Lock()
		for domain := range writes {
			st.dirty[domain] = true
		}
		st.mu.Unlock()
		log.Print("保存站点统计失败，稍后重试")
	}
}

func (s *Server) observe(domain, ip string, failed []string) {
	st := s.stats
	st.mu.Lock()
	defer st.mu.Unlock()
	h := st.entries[domain]
	if h == nil {
		h = &history{}
		st.entries[domain] = h
	}
	now := time.Now().UTC()
	n := now.Unix() / 3600
	row := &h.Hours[n%24]
	if row.Start != n {
		*row = hour{Start: n}
	}
	if len(failed) == 0 {
		row.Visits++
	} else {
		row.Reports++
		h.Recent = append([]failure{{now, ip, failed}}, h.Recent[:min(len(h.Recent), 9)]...)
	}
	st.dirty[domain] = true
}

func (st *siteStats) summary(domain string, details bool) usage {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out usage
	if h := st.entries[domain]; h != nil {
		now := time.Now().Unix() / 3600
		for _, row := range h.Hours {
			if row.Start > now-24 && row.Start <= now {
				out.Visits += row.Visits
				out.Reports += row.Reports
			}
		}
		if details {
			for _, f := range h.Recent {
				if f.At.Unix()/3600 > now-24 {
					out.Recent = append(out.Recent, f)
				}
			}
		}
	}
	return out
}

func (st *siteStats) retain(sites []Site) {
	keep := make(map[string]bool, len(sites))
	for _, v := range sites {
		keep[v.Domain] = true
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for name := range st.entries {
		if !keep[name] {
			delete(st.entries, name)
			st.dirty[name] = true
		}
	}
}

type certificateCache struct {
	mu       sync.Mutex
	revision atomic.Uint64
	seen     uint64
	dir      string
	until    time.Time
	entries  map[string]certificate
}

func (c *certificateCache) get(dir string) map[string]certificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	rev := c.revision.Load()
	if c.dir != dir || c.seen != rev || time.Now().After(c.until) {
		c.entries = certificates(dir)
		c.seen, c.dir, c.until = rev, dir, time.Now().Add(30*time.Second)
	}
	return c.entries
}

type certificate struct {
	Issuer  string    `json:"issuer"`
	Expires time.Time `json:"expires"`
	From    time.Time `json:"from"`
}

func certificates(dir string) map[string]certificate {
	found := map[string]certificate{}
	_ = filepath.WalkDir(filepath.Join(dir, "certificates"), func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(name, ".crt") {
			return nil
		}
		b, err := os.ReadFile(name)
		if err != nil {
			return nil
		}
		block, _ := pem.Decode(b)
		if block == nil {
			return nil
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil
		}
		for _, domain := range cert.DNSNames {
			if cert.NotAfter.After(found[domain].Expires) {
				found[domain] = certificate{cert.Issuer.CommonName, cert.NotAfter, cert.NotBefore}
			}
		}
		return nil
	})
	return found
}

func (s *Server) usageAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("overview") == "1" {
		writeJSON(w, 200, s.stats.overview(s.store.state.Sites, time.Now()))
		return
	}
	rows := map[string]usage{}
	domain := r.URL.Query().Get("domain")
	for _, site := range s.store.state.Sites {
		if domain == "" || domain == site.Domain {
			rows[site.Domain] = s.stats.summary(site.Domain, domain == site.Domain)
		}
	}
	dir := filepath.Join(s.store.dir, s.store.state.certificateDir())
	s.mu.Unlock()
	defer s.mu.Lock()
	var list map[string]certificate
	if domain == "" {
		list = s.certs.get(dir)
	}
	writeJSON(w, 200, map[string]any{"usage": rows, "certificates": list})
}

// Snapshot all current sites against one clock boundary. The overview does not
// need visitor addresses, failed URLs, or a certificate scan on every refresh.
type siteSeries struct {
	Visits  [24]int64 `json:"visits"`
	Reports [24]int64 `json:"reports"`
}

type trafficOverview struct {
	Start time.Time             `json:"start"`
	Sites map[string]siteSeries `json:"sites"`
}

func (st *siteStats) overview(sites []Site, now time.Time) trafficOverview {
	start := now.UTC().Truncate(time.Hour).Add(-23 * time.Hour)
	first := start.Unix() / 3600
	out := trafficOverview{Start: start, Sites: make(map[string]siteSeries, len(sites))}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, site := range sites {
		h := st.entries[site.Domain]
		if h == nil {
			continue
		}
		var series siteSeries
		for _, v := range h.Hours {
			if i := v.Start - first; i >= 0 && i < 24 {
				series.Visits[i] = v.Visits
				series.Reports[i] = v.Reports
			}
		}
		out.Sites[site.Domain] = series
	}
	return out
}
