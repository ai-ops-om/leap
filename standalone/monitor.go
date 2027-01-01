package standalone

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

type monitorOptions struct {
	DNS         bool `json:"dns"`
	Certificate bool `json:"certificate"`
	Targets     bool `json:"targets"`
	Expiry      bool `json:"expiry"`
	Service     bool `json:"service"`
	Update      bool `json:"update"`
	Disk        bool `json:"disk"`
	Backup      bool `json:"backup"`
	Daily       bool `json:"daily"`
	Notify      bool `json:"notify"`
	NoRecovery  bool `json:"no_recovery"`
}

func (o monitorOptions) sites() bool { return o.DNS || o.Certificate || o.Targets || o.Expiry }
func (o monitorOptions) enabled(kind string) bool {
	switch kind {
	case "dns":
		return o.DNS
	case "certificate", "issuer":
		return o.Certificate
	case "targets":
		return o.Targets
	case "expiry":
		return o.Expiry
	case "disk":
		return o.Disk
	case "service":
		return o.Service
	case "update":
		return o.Update
	case "backup":
		return o.Backup
	case "daily":
		return o.Daily
	}
	return false
}

var monitorLabels = map[string]string{
	"dns": "解析异常", "certificate": "证书有效期", "issuer": "证书签发", "expiry": "域名有效期",
	"targets": "目标异常", "disk": "磁盘空间", "service": "服务状态", "update": "版本更新",
	"backup": "自动备份", "daily": "访问日报",
}

type monitorState struct {
	Active     bool
	Version    string
	LastUpdate string
	Day        string
	LastCheck  time.Time
	Results    map[string]siteHealth
	Issues     map[string]string
	Pending    map[string]string
}
type tlsEvent struct{ domain, message string }
type monitor struct {
	cancel context.CancelFunc
	client func(Settings) *probeClient
	monitorState
	started, running, dirty bool
	next, retry             time.Time
	revision                uint64
	wake                    chan struct{}
	tls                     chan tlsEvent
	registry                registryCache
}

var healthBucket = []byte("monitor_v1")

func (s *Server) initMonitor() error {
	m := &s.watch
	m.client = newProbeClient
	m.tls = make(chan tlsEvent, 128)
	m.wake = make(chan struct{}, 1)
	m.Results = map[string]siteHealth{}
	m.Issues = map[string]string{}
	m.Pending = map[string]string{}
	return s.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(healthBucket)
		if b == nil {
			return nil
		}
		plain, err := s.store.open(Account{ID: "monitor", Sealed: string(b.Get([]byte("state")))})
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(plain), &m.monitorState)
	})
}

// All persistent state is owned by Server.mu. Network I/O always runs outside it.
func (s *Server) saveMonitor() {
	m := &s.watch
	if !m.dirty {
		return
	}
	raw, err := json.Marshal(m.monitorState)
	if err == nil {
		sealed := s.store.seal("monitor", string(raw))
		err = s.store.db.Update(func(tx *bolt.Tx) error {
			b, e := tx.CreateBucketIfNotExists(healthBucket)
			if e != nil {
				return e
			}
			return b.Put([]byte("state"), []byte(sealed))
		})
	}
	if err != nil {
		s.logs.service.add(logEntry{Level: "error", Logger: "monitor", Message: "监控记录保存失败，请检查磁盘空间"})
		return
	}
	m.dirty = false
}
func (s *Server) watchOptions() monitorOptions { return s.sec.Delivery.Options.Monitor }
func (s *Server) notice(kind, name, msg string) {
	o := s.watchOptions()
	if !o.enabled(kind) {
		return
	}
	text := strings.TrimSpace(monitorLabels[kind] + " · " + name + " " + msg)
	s.logs.service.add(logEntry{Level: "info", Logger: "monitor", Message: text})
	if o.Notify {
		s.watch.Pending[kind+"/"+name] = text
		s.watch.dirty = true
	}
}
func (s *Server) condition(kind, name, msg string) {
	m := &s.watch
	o := s.watchOptions()
	key := kind + "/" + name
	if !o.enabled(kind) || m.Issues[key] == msg {
		return
	}
	m.dirty = true
	if msg != "" {
		m.Issues[key] = msg
		s.notice(kind, name, msg)
	} else {
		delete(m.Issues, key)
		delete(m.Pending, key)
		if !o.NoRecovery {
			s.notice(kind, name, "已恢复")
		}
	}
}

func (s *Server) startMonitor() {
	m := &s.watch
	if m.started {
		return
	}
	m.started = true
	previous := m.Version
	if m.Active {
		s.notice("service", "", "检测到上次未正常退出，服务已重新启动")
	} else {
		s.notice("service", "", "服务已启动")
	}
	if previous != "" && previous != s.options.Version && s.updates.info().Target != s.options.Version {
		s.notice("update", "", previous+" → "+s.options.Version+" 已启动")
	}
	m.Version = s.options.Version
	m.Active = true
	m.dirty = true
	s.saveMonitor()
	s.jobs.wg.Go(func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			s.monitorTick(time.Now())
			select {
			case <-s.jobs.ctx.Done():
				return
			case <-tick.C:
			case <-m.wake:
			}
		}
	})
}

func (s *Server) resetMonitor(old deliveryConfig) {
	m := &s.watch
	d := s.sec.Delivery
	o := d.Options.Monitor
	recipientChanged := d.BotToken != old.BotToken || d.Options.AlertID != old.Options.AlertID || o.Notify != old.Options.Monitor.Notify
	if o == old.Options.Monitor && !recipientChanged {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.revision++
	m.next = time.Time{}
	m.retry = time.Time{}
	if recipientChanged {
		clear(m.Pending)
	}
	for k := range m.Pending {
		kind, _, _ := strings.Cut(k, "/")
		if !o.enabled(kind) {
			delete(m.Pending, k)
		}
	}
	clear(m.Results)
	m.LastCheck = time.Time{}
	for k := range m.Issues {
		kind, _, _ := strings.Cut(k, "/")
		if !o.enabled(kind) {
			delete(m.Issues, k)
		} else if o.Notify && recipientChanged {
			m.Pending[k] = monitorLabels[kind] + " · " + strings.TrimPrefix(k, kind+"/") + " " + m.Issues[k]
		}
	}
	m.dirty = true
	s.saveMonitor()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (s *Server) monitorTick(now time.Time) {
	info := s.updates.info()
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &s.watch
	o := s.watchOptions()
	if s.jobs.ctx.Err() != nil {
		return
	}
	for len(m.tls) > 0 {
		e := <-m.tls
		if e.domain == s.adminDomain() || slices.ContainsFunc(s.store.state.Sites, func(v Site) bool { return v.Domain == e.domain && v.Enabled }) {
			s.condition("issuer", e.domain, e.message)
			if e.message == "" && o.Certificate {
				m.next = time.Time{}
			}
		}
	}
	s.checkUpdateStatus(info)
	if o.Disk {
		s.checkDisk(s.logs.monitor.snapshot().Disk)
	}
	local := now.In(backupZone)
	if o.Daily && local.Hour() >= 8 && m.Day != local.Format("2006-01-02") {
		m.Day = local.Format("2006-01-02")
		m.dirty = true
		traffic := s.stats.overview(s.store.state.Sites, now)
		var hits, reports int64
		for _, series := range traffic.Sites {
			for i := range series.Visits {
				hits += series.Visits[i]
				reports += series.Reports[i]
			}
		}
		s.notice("daily", "", fmt.Sprintf("%s 近 24 小时（含当前小时）共 %d 个站点，访问 %d 次，失败上报 %d 次", m.Day, len(s.store.state.Sites), hits, reports))
	}
	if o.sites() && !m.running && !now.Before(m.next) {
		s.beginScan(now)
	}
	s.saveMonitor()
	if len(m.Pending) > 0 && o.Notify && !now.Before(m.retry) {
		s.sendNotices(now)
	}
}

func (s *Server) checkDisk(disk *diskUsage) {
	if disk == nil || disk.Total == 0 {
		return
	}
	msg := ""
	if disk.Available < disk.Total/10 {
		msg = "数据盘可用空间不足 10%"
	}
	s.condition("disk", "", msg)
}

func (s *Server) checkUpdateStatus(info updateInfo) {
	if info.Target == "" {
		return
	}
	phase := info.Phase
	switch phase {
	case "success", "failed", "rolled_back", "recovery_failed":
	default:
		return
	}
	id := phase + " " + info.Target
	if s.watch.LastUpdate == id {
		return
	}
	s.watch.LastUpdate = id
	s.watch.dirty = true
	if phase == "success" {
		if s.watch.Issues["update/"] != "" {
			delete(s.watch.Issues, "update/")
			s.notice("update", "", info.Target+" 更新成功，已恢复")
		} else {
			s.notice("update", "", info.Target+" 更新成功")
		}
	} else {
		s.condition("update", "", info.Target+" "+map[string]string{"failed": "下载或验证失败", "rolled_back": "更新失败，已回滚", "recovery_failed": "自动回滚失败，请检查服务"}[phase])
	}
}

func (s *Server) sendNotices(now time.Time) {
	m := &s.watch
	d := s.sec.Delivery
	if d.BotToken == "" || d.Options.AlertID == "" {
		return
	}
	keys := make([]string, 0, len(m.Pending))
	for k := range m.Pending {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Aggregate transitions. Never include a URL, user credentials or raw error.
	text := "leap · " + s.options.Version + " · " + now.In(backupZone).Format("01-02 15:04") + " (UTC+8)"
	ip := s.store.state.Settings.IPv4
	if ip == "" {
		ip = s.store.state.Settings.IPv6
	}
	if ip != "" {
		text += "\n服务器 " + ip
	}
	batch := map[string]string{}
	for _, k := range keys {
		line := m.Pending[k]
		if len(text)+len(line) > 3500 {
			break
		}
		text += "\n" + line
		batch[k] = line
	}
	rev := m.revision
	ctx, cancel := context.WithTimeout(s.jobs.ctx, 15*time.Second)
	defer cancel()
	_, err := outside(s, func() (struct{}, error) {
		return struct{}{}, s.jobs.telegram(ctx, d.BotToken, d.Options.AlertID, text, nil)
	})
	if rev != m.revision {
		return
	}
	if err != nil {
		m.retry = now.Add(5 * time.Minute)
	} else {
		for k, line := range batch {
			if m.Pending[k] == line {
				delete(m.Pending, k)
			}
		}
		m.dirty = true
	}
	s.recordDelivery("monitor", "监控通知", err, false)
	s.saveMonitor()
}

// Run at most one scan and at most four network workers per instance.
func (s *Server) beginScan(now time.Time) {
	m := &s.watch
	m.running = true
	m.next = now.Add(5 * time.Minute)
	rev := m.revision
	state := s.store.state
	o := s.watchOptions()
	dir := filepath.Join(s.store.dir, state.certificateDir())
	admin := s.adminDomain()
	if s.options.HTTPOnly {
		o.Certificate = false
	}
	ctx, cancel := context.WithCancel(s.jobs.ctx)
	m.cancel = cancel
	s.jobs.wg.Go(func() {
		defer cancel()
		p := m.client(state.Settings)
		var certs map[string]certificate
		if o.Certificate {
			certs = s.certs.get(dir)
		}
		sites := make(chan Site, len(state.Sites)+1)
		for _, v := range state.Sites {
			if v.Enabled {
				sites <- v
			}
		}
		if admin != "" {
			sites <- Site{Domain: admin}
		}
		close(sites)
		results := make(chan siteHealth, len(sites))
		var workers sync.WaitGroup
		for range 4 {
			workers.Go(func() {
				for site := range sites {
					if ctx.Err() != nil {
						return
					}
					opt := o
					if site.Domain == admin {
						opt.Targets = false
					}
					deadline, cancel := context.WithTimeout(ctx, 45*time.Second)
					row := checkSite(deadline, p, &m.registry, site, state.Settings, certs[site.Domain], opt, now)
					cancel()
					results <- row
				}
			})
		}
		workers.Wait()
		close(results)
		s.mu.Lock()
		defer s.mu.Unlock()
		m.running = false
		m.cancel = nil
		if ctx.Err() != nil || rev != m.revision {
			return
		}
		if !slices.EqualFunc(state.Sites, s.store.state.Sites, sameProbeSite) || admin != s.adminDomain() || state.Settings != s.store.state.Settings || state.CertificateGeneration != s.store.state.CertificateGeneration {
			m.next = time.Now().Add(15 * time.Second)
			return
		}
		clear(m.Results)
		valid := map[string]bool{}
		for row := range results {
			m.Results[row.Domain] = row
			valid[row.Domain] = true
			if row.Root != "" {
				valid[row.Root] = true
			}
			for _, kind := range []string{"dns", "targets", "certificate", "expiry"} {
				name := row.Domain
				if kind == "expiry" {
					name = row.Root
					if name == "" || row.Registration == "未知" {
						continue
					}
				}
				if kind == "targets" && row.Indeterminate {
					continue
				}
				if kind == "certificate" && certs[name].Expires.IsZero() {
					continue
				}
				s.condition(kind, name, row.Problems[kind])
			}
		}
		for key := range m.Issues {
			_, name, _ := strings.Cut(key, "/")
			if name != "" && !valid[name] && !strings.HasPrefix(key, "backup/") {
				delete(m.Issues, key)
				delete(m.Pending, key)
			}
		}
		m.LastCheck = now
		m.dirty = true
		s.saveMonitor()
		select {
		case m.wake <- struct{}{}:
		default:
		}
	})
}

// Forget obsolete probe results as soon as a site changes. A new check is
// debounced so batch updates never trigger one full scan per record.
func (s *Server) refreshChecks(old, next state) {
	m := &s.watch
	if !s.watchOptions().sites() {
		return
	}
	oldAdmin, newAdmin := s.options.adminConfig(old).Domain, s.options.adminConfig(next).Domain
	changed := old.Settings != next.Settings || old.CertificateGeneration != next.CertificateGeneration || oldAdmin != newAdmin
	if !changed && slices.EqualFunc(old.Sites, next.Sites, sameProbeSite) {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.revision++
	m.next = time.Now().Add(5 * time.Second)
	clear(m.Results)
	m.LastCheck = time.Time{}
	keep := map[string]bool{}
	for _, site := range next.Sites {
		if site.Enabled {
			keep[site.Domain] = true
		}
	}
	if newAdmin != "" {
		keep[newAdmin] = true
	}
	for key := range m.Issues {
		kind, name, _ := strings.Cut(key, "/")
		if (kind == "dns" || kind == "issuer" || kind == "targets" || kind == "certificate") && !keep[name] || kind == "expiry" && old.CertificateGeneration != next.CertificateGeneration {
			delete(m.Issues, key)
			delete(m.Pending, key)
		}
	}
	m.dirty = true
}

func sameProbeSite(a, b Site) bool {
	return a.ID == b.ID && a.Domain == b.Domain && a.Enabled == b.Enabled && slices.Equal(a.destinations(), b.destinations()) && a.Fallback.Source == b.Fallback.Source && slices.Equal(a.Fallback.URLs, b.Fallback.URLs)
}
func (s *Server) healthAPI(w http.ResponseWriter, r *http.Request) {
	m := &s.watch
	if r.Method == "POST" {
		if !s.watchOptions().sites() {
			writeError(w, 400, "请先开启并保存站点监控")
			return
		}
		if m.running || time.Since(m.LastCheck) < time.Minute {
			writeError(w, 409, "检测进行中或刚刚完成，请稍后再试")
			return
		}
		if !s.confirmOnly(w, r, "立即检查站点健康状态") {
			return
		}
		s.beginScan(time.Now())
		writeJSON(w, 202, map[string]bool{"running": true})
		return
	}
	domain := r.URL.Query().Get("domain")
	if domain != "" {
		row, ok := m.Results[domain]
		writeJSON(w, 200, map[string]any{"available": ok, "result": row, "running": m.running})
		return
	}
	writeJSON(w, 200, map[string]any{"checked": m.LastCheck.Unix(), "running": m.running, "sites": len(m.Results), "issues": m.Issues})
}
