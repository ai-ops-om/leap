package standalone

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ai-ops-om/leap/gateway"
)

//go:embed ui/*
var assets embed.FS

type session struct {
	HTTPSDomain string
	device
	CSRF    string
	Pending *enrollment
}

type loginAttempt struct {
	Count int
	Until time.Time
}

type Server struct {
	watch         monitor
	listener      *adminListener
	sec           securityState
	lastAlert     uint64
	unread        int
	jobs          *deliveryJobs
	gatewayApp    *gateway.App
	activeStorage string
	activeAdmin   adminHTTPS
	updates       *updateManager
	stats         *siteStats
	logs          *localLogs
	mu            sync.Mutex
	configMu      sync.RWMutex
	dnsJobs       dnsScheduler
	certs         certificateCache
	store         *localStore
	options       Options
	sessions      map[string]session
	attempts      map[string]loginAttempt
	factory       func(Account) DNS
	apply         func(state) error
	discovery     func(context.Context) (Settings, error)
}

func New(o Options) (*Server, string, error) {
	if err := o.validate(); err != nil {
		return nil, "", err
	}
	if o.AdminDomain != "" {
		o.AdminDomain, _ = normalizeDomain(o.AdminDomain)
	}
	dir, err := filepath.Abs(o.DataDir)
	if err != nil {
		return nil, "", err
	}
	o.DataDir = dir
	s, err := openStore(dir)
	if err != nil {
		return nil, "", err
	}
	if err = checkDB(s.db); err != nil {
		s.db.Close()
		return nil, "", fmt.Errorf("数据库完整性检查失败：%w", err)
	}
	if err = s.onVersion(o.Version); err != nil {
		s.db.Close()
		return nil, "", err
	}
	server := &Server{store: s, options: o, sessions: map[string]session{}, attempts: map[string]loginAttempt{}, factory: newProvider}
	server.apply = server.applyGateway

	server.discovery = discoverIP
	code := ""
	if s.state.Password == "" {
		file := filepath.Join(dir, "setup-code")
		b, e := os.ReadFile(file)
		if e == nil && server.validSetupCode(string(b)) {
			code = strings.TrimSpace(string(b))
		} else {
			code = randomID(24)
			sum := sha256.Sum256([]byte(code))
			next := copyState(s.state)
			next.SetupHash = hex.EncodeToString(sum[:])
			if e = os.WriteFile(file, []byte(code+"\n"), 0600); e != nil {
				s.db.Close()
				return nil, "", e
			}
			if e = s.save(next); e != nil {
				s.db.Close()
				return nil, "", e
			}
		}
	}
	if err = server.readSecurity(); err != nil {
		s.db.Close()
		return nil, "", err
	}
	for _, e := range server.readAudit(auditLimit) {
		if e.Alert {
			server.lastAlert = max(e.ID, server.lastAlert)
			if e.ID > server.sec.ReadThrough {
				server.unread++
			}
		}
	}
	if err = server.initMonitor(); err != nil {
		s.db.Close()
		return nil, "", fmt.Errorf("无法读取本机监控状态：%w", err)
	}
	server.options.proxyKey = randomID(32)
	server.options.logKey = randomID(16)
	server.logs = &localLogs{tls: server.watch.tls, key: server.options.logKey, certs: &server.certs}
	if err = server.logs.startHistory(s.db); err != nil {
		s.db.Close()
		return nil, "", fmt.Errorf("读取本机请求日志失败：%w", err)
	}
	server.updates = newUpdateManager(o.Version)
	server.stats = newSiteStats(s.db)
	server.stats.retain(s.state.Sites)
	server.logs.monitor = newServiceMonitor(o.DataDir)
	server.publishRules()
	logDestinations.Store(server.logs.key, server.logs)
	server.startDelivery()
	server.jobs.wg.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-server.jobs.ctx.Done():
				return
			case now := <-tick.C:
				server.expireGrants(now)
			}
		}
	})
	server.monitorDatabase()
	server.startDNS()
	return server, code, nil
}

func (s *Server) Close() error {
	s.dnsJobs.cancel()
	s.dnsJobs.wg.Wait()
	s.jobs.close()
	s.mu.Lock()
	if s.watch.started {
		s.watch.Active = false
		s.watch.dirty = true
		s.saveMonitor()
	}
	s.mu.Unlock()
	s.configMu.Lock()
	defer s.configMu.Unlock()
	logDestinations.Delete(s.logs.key)
	s.logs.monitor.close()
	s.stats.close()
	// Caddy can close and reopen its writer on a config reload. Only the
	// owner of the database should stop the history worker.
	close(s.logs.stop)
	err := <-s.logs.done
	return errors.Join(err, s.store.checkpoint(), s.store.db.Close())
}

func (s *Server) StartGateway() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.apply(s.store.state); err != nil {
		return err
	}
	s.startMonitor()
	return nil
}

// AdminConnState is the connection callback for the separate management listener.
func (s *Server) AdminConnState(c net.Conn, state http.ConnState) {
	s.logs.monitor.admin.Observe(c, state)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", s.api)
	files, _ := fs.Sub(assets, "ui")
	static := http.FileServer(http.FS(files))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		static.ServeHTTP(w, r)
	}))
	return s.adminEntry(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if r.Method != "GET" && r.Method != "HEAD" {
			origin := r.Header.Get("Origin")
			u, err := url.Parse(origin)
			if err != nil || origin == "" || u.Host != r.Host || (u.Scheme != "http" && u.Scheme != "https") {
				writeError(w, 403, "请从管理页面操作，不支持其他网站发起的请求")
				return
			}
			if r.URL.Path != "/api/restore" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				writeError(w, 415, "请使用 JSON 请求")
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	if a, ok := w.(*auditedResponse); ok {
		if site, ok := v.(Site); ok && site.DNSStatus == "error" {
			a.entry.Result = "解析失败"
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return errors.New("填写内容不完整或格式不正确")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("请求中包含多余内容")
	}
	return nil
}

func (s *Server) current(r *http.Request) (session, bool) {
	c, err := r.Cookie("gateway_session")
	if err != nil {
		return session{}, false
	}
	v, ok := s.sessions[c.Value]
	if !ok || time.Now().After(v.Until) {
		delete(s.sessions, c.Value)
		return session{}, false
	}
	v.LastSeen = time.Now().UTC()
	s.sessions[c.Value] = v
	return v, true
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request) session {
	now := time.Now()
	for token, v := range s.sessions {
		if now.After(v.Until) {
			delete(s.sessions, token)
		}
	}
	if c, err := r.Cookie("gateway_session"); err == nil {
		delete(s.sessions, c.Value)
	}
	if len(s.sessions) >= 20 {
		var oldest string
		for key, session := range s.sessions {
			if oldest == "" || session.LastSeen.Before(s.sessions[oldest].LastSeen) {
				oldest = key
			}
		}
		delete(s.sessions, oldest)
	}
	token := randomID(32)
	v := session{CSRF: randomID(24), device: device{ID: randomID(16), IP: s.clientIP(r), Name: deviceName(r.UserAgent()), Login: now.UTC(), LastSeen: now.UTC(), Until: now.Add(12 * time.Hour).UTC()}}
	if s.throughHTTPS(r) {
		v.HTTPSDomain = s.adminDomain()
	}
	s.sessions[token] = v
	secure := r.TLS != nil || (s.adminDomain() != "" && strings.EqualFold(strings.Split(r.Host, ":")[0], s.adminDomain()))
	http.SetCookie(w, &http.Cookie{Name: "gateway_session", Value: token, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
	if r.URL.Path == "/api/login" || r.URL.Path == "/api/setup" {
		if reason := s.rememberDevice(w, r, secure); reason != "" {
			s.securityAlert(r, reason)
		}
	}
	return v
}

func (s *Server) limited(r *http.Request) bool {
	now := time.Now()
	for k, v := range s.attempts {
		if now.After(v.Until) {
			delete(s.attempts, k)
		}
	}
	host := s.clientIP(r)
	v := s.attempts[host]
	if v.Count >= 10 && now.Before(v.Until) {
		return true
	}
	if len(s.attempts) > 4096 {
		return true
	}
	v.Count++
	v.Until = now.Add(10 * time.Minute)
	s.attempts[host] = v
	return false
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	// Serialize configuration changes separately. Sync requests may run together
	// because they merge one site at a time into the current state under mu.
	if r.Method != "GET" && r.Method != "HEAD" && path != "/api/login" && path != "/api/logout" && !strings.HasPrefix(path, "/api/security/") {
		if strings.HasPrefix(path, "/api/sites/") && strings.HasSuffix(path, "/sync") {
			s.configMu.RLock()
			defer s.configMu.RUnlock()
		} else {
			s.configMu.Lock()
			defer s.configMu.Unlock()
		}
	}
	s.mu.Lock()
	current, authenticated := s.current(r)
	if path == "/api/update" && r.Method == "GET" && authenticated {
		// A slow release check must not pause other console requests.
		s.mu.Unlock()
		var msg string
		if check := r.URL.Query().Get("check"); check != "" {
			msg = s.updates.check(r.Context(), check == "force")
		}
		info := s.updates.info()
		info.Message = msg
		writeJSON(w, 200, info)
		return
	}
	defer s.mu.Unlock()
	if r.Method != "GET" && r.Method != "HEAD" && (authenticated || path == "/api/login" || path == "/api/setup") {
		aw := s.startAudit(w, r, authenticated)
		defer s.finishAudit(aw)
		w = aw
	}
	value := s.store.state
	if path == "/api/status" && r.Method == "GET" {
		writeJSON(w, 200, map[string]any{"setup_required": value.Password == "", "authenticated": authenticated, "csrf": current.CSRF, "http_only": s.options.HTTPOnly, "admin_domain": s.adminDomain()})
		return
	}
	if (path == "/api/setup" || path == "/api/setup/discover") && r.Method == "POST" {
		if value.Password != "" {
			writeError(w, 409, "已经完成首次设置，请登录")
			return
		}
		if s.limited(r) {
			writeError(w, 429, "尝试次数过多，请十分钟后重试")
			return
		}
		var input struct {
			Code string `json:"code"`
			Settings
			Password string `json:"password"`
		}
		if err := decode(w, r, &input); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !s.validSetupCode(input.Code) {
			writeError(w, 403, "初始化码不匹配。请使用这台机器最新启动时显示的 32 位初始化码，或重新打开快速设置链接。")
			return
		}
		if path == "/api/setup/discover" {
			s.discoverAPI(w, r)
			return
		}
		settings, err := validateSettings(input.Settings)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		hash, err := hashPassword(input.Password)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		next := copyState(value)
		next.Settings = settings
		next.Password = hash
		next.SetupHash = ""
		if err = s.commit(next); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		_ = os.Remove(filepath.Join(s.store.dir, "setup-code"))
		clear(s.attempts)
		v := s.newSession(w, r)
		writeJSON(w, 200, map[string]string{"csrf": v.CSRF})
		return
	}
	if path == "/api/login" && r.Method == "POST" {
		if s.limited(r) {
			writeError(w, 429, "尝试次数过多，请十分钟后重试")
			return
		}
		var input struct {
			Password string `json:"password"`
			OTP      string `json:"otp"`
		}
		if decode(w, r, &input) != nil {
			writeError(w, 400, "请输入密码")
			return
		}
		ip := s.clientIP(r)
		passwordOK := value.Password != "" && bcrypt.CompareHashAndPassword([]byte(value.Password), []byte(input.Password)) == nil
		if passwordOK && s.sec.Secret != "" && input.OTP == "" {
			a := s.attempts[ip]
			a.Count--
			s.attempts[ip] = a
			writeJSON(w, 202, map[string]bool{"requires_otp": true})
			return
		}
		if !passwordOK || s.verifyFactor(r, input.OTP) != nil {
			if s.attempts[ip].Count == 3 {
				s.securityAlert(r, "连续登录失败")
			}
			writeError(w, 401, "密码或验证码不正确，请使用未用过的验证码")
			return
		}
		delete(s.attempts, ip)
		v := s.newSession(w, r)
		writeJSON(w, 200, map[string]string{"csrf": v.CSRF})
		return
	}
	if !authenticated {
		writeError(w, 401, "请先登录管理后台")
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && subtle.ConstantTimeCompare([]byte(current.CSRF), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
		writeError(w, 403, "登录状态已更新，请刷新页面重试")
		return
	}
	switch {
	case path == "/api/security/heartbeat" && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"unread": s.unread, "denied": s.logs.denied.Load()})
	case path == "/api/security" && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"enabled": s.sec.Secret != "", "remaining": len(s.sec.Recovery), "devices": s.devices(current), "unread": s.unread, "last_alert": s.lastAlert, "delivery": s.deliveryInfo()})
	case path == "/api/security/audit" && r.Method == "GET":
		after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
		reset := r.URL.Query().Get("stream") != s.logs.key
		if reset {
			after = 0
		}
		writeJSON(w, 200, map[string]any{"stream": s.logs.key, "reset": reset, "limit": auditLimit, "events": s.auditSince(auditLimit, after), "last_alert": s.lastAlert, "unread": s.unread})
	case path == "/api/security/read" && r.Method == "POST":
		s.acknowledge(w, r)
	case path == "/api/security/revoke" && r.Method == "POST":
		s.revoke(w, r, current)
	case (path == "/api/security/delivery" || path == "/api/security/test" || path == "/api/security/send") && r.Method == "POST":
		s.deliveryAPI(w, r, strings.TrimPrefix(path, "/api/security/"))
	case strings.HasPrefix(path, "/api/security/") && r.Method == "POST":
		s.factorAPI(w, r, strings.TrimPrefix(path, "/api/security/"), current)
	case path == "/api/update" && r.Method == "POST":
		var input struct {
			credentials
			Version string `json:"version"`
		}
		if err := decode(w, r, &input); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !s.confirmMutation(w, r, input.credentials, "更新 Leap 版本") {
			return
		}
		if releaseTag.MatchString(input.Version) {
			auditObject(w, input.Version, 0)
		}
		if err := s.updates.queue(input.Version, s.store.snapshot); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 202, map[string]any{"version": input.Version})
	case path == "/api/restore" && r.Method == "POST":
		s.restoreAPI(w, r)
	case path == "/api/backup" && r.Method == "POST":
		s.backupAPI(w, r)
	case path == "/api/logout" && r.Method == "POST":
		c, _ := r.Cookie("gateway_session")
		delete(s.sessions, c.Value)
		http.SetCookie(w, &http.Cookie{Name: "gateway_session", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		writeJSON(w, 200, map[string]bool{"ok": true})
	case path == "/api/state" && r.Method == "GET":
		revision := s.stateRevision(r)
		if r.URL.Query().Get("revision") == revision {
			writeJSON(w, 200, map[string]any{"unchanged": true})
			return
		}
		accounts := []Account{}
		for _, a := range value.Accounts {
			a.Sealed = ""
			a.Secret = ""
			accounts = append(accounts, a)
		}
		info := s.adminInfo(r)
		mfa := s.sec.Secret != ""
		s.mu.Unlock()
		defer s.mu.Lock()
		writeJSON(w, 200, map[string]any{"revision": revision, "mfa": mfa, "settings": value.Settings, "admin_https": info, "accounts": accounts, "sites": value.Sites, "groups": value.Groups, "http_only": s.options.HTTPOnly, "http_port": s.options.HTTPPort, "https_port": s.options.HTTPSPort})
	case path == "/api/discover" && r.Method == "POST":
		s.discoverAPI(w, r)
	case path == "/api/admin-ips" && (r.Method == "GET" || r.Method == "POST"):
		s.adminIPsAPI(w, r)
	case path == "/api/admin-access" && r.Method == http.MethodPut:
		s.setProtection(w, r, current)
	case path == "/api/admin-entry" && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
		s.setEntry(w, r, current)
	case path == "/api/admin-https" && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
		s.setAdminHTTPS(w, r)
	case path == "/api/admin-https/check" && r.Method == http.MethodGet:
		domain := s.adminDomain()
		if domain == "" || s.options.HTTPOnly {
			writeError(w, 409, "请先启用后台 HTTPS")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		// The handshake can wait for certificate issuance. Keep the console responsive.
		s.mu.Unlock()
		expires, err := checkAdminHTTPS(ctx, domain, s.options.HTTPSPort, value.Settings)
		s.mu.Lock()
		if domain != s.adminDomain() {
			writeError(w, 409, "后台域名已变更，请刷新后重试")
			return
		}
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"domain": domain, "expires": expires})
	case path == "/api/settings" && r.Method == "PUT":
		var in struct {
			Settings
			credentials
		}
		if err := decode(w, r, &in); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !s.confirmMutation(w, r, in.credentials, "修改服务器公网 IP") {
			return
		}
		input, err := validateSettings(in.Settings)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		next := copyState(value)
		if input != next.Settings {
			next.Settings = input
			for i := range next.Sites {
				if next.Sites[i].AccountID == "" {
					continue
				}
				next.Sites[i].RetryAt = 0
				next.Sites[i].DNSStatus = "pending"
				next.Sites[i].Message = "服务器 IP 已修改，请重新同步解析"
			}
		}
		if err = s.commit(next); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, input)
	case path == "/api/password" && r.Method == "PUT":
		var input struct {
			Old      string `json:"old"`
			OTP      string `json:"otp"`
			Password string `json:"password"`
		}
		if decode(w, r, &input) != nil {
			writeError(w, 400, "请输入当前密码")
			return
		}
		if !s.reauth(w, r, credentials{input.Old, input.OTP}) {
			return
		}
		hash, err := hashPassword(input.Password)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		next := copyState(value)
		next.Password = hash
		if err = s.store.save(next); err != nil {
			writeError(w, 500, "密码未保存")
			return
		}
		clear(s.sessions)
		v := s.newSession(w, r)
		writeJSON(w, 200, map[string]string{"csrf": v.CSRF})
	case path == "/api/accounts" && r.Method == "POST":
		s.saveAccount(w, r, "")
	case strings.HasPrefix(path, "/api/accounts/"):
		s.accountAPI(w, r, strings.TrimPrefix(path, "/api/accounts/"))
	case path == "/api/groups" && r.Method == "POST":
		s.groupAPI(w, r)
	case path == "/api/batch/sync" && r.Method == "GET":
		progress := s.dnsJobs.batch
		if progress == nil || progress.ID != r.URL.Query().Get("id") {
			writeError(w, 404, "同步任务已结束，请刷新站点列表")
			return
		}
		writeJSON(w, 200, progress)
	case path == "/api/batch" && r.Method == "POST":
		s.batchAPI(w, r)
	case path == "/api/service-metrics" && r.Method == "GET":
		writeJSON(w, 200, s.logs.monitor.snapshot())
	case path == "/api/health" && (r.Method == "GET" || r.Method == "POST"):
		s.healthAPI(w, r)
	case path == "/api/usage" && r.Method == "GET":
		s.usageAPI(w, r)
	case path == "/api/logs" && r.Method == "GET":
		s.logsAPI(w, r)
	case path == "/api/sites" && r.Method == "POST":
		s.saveSite(w, r, "")
	case strings.HasPrefix(path, "/api/sites/"):
		s.siteAPI(w, r, strings.TrimPrefix(path, "/api/sites/"))
	default:
		writeError(w, 404, "找不到此操作")
	}
}

func (s *Server) commit(next state) error {
	old := s.store.state
	if next.AdminHTTPS.AllowedIPs == "" || old.AdminHTTPS.Domain != next.AdminHTTPS.Domain {
		next.AdminGrants = nil
	}
	if err := s.store.save(next); err != nil {
		return errors.New("配置未保存，请检查磁盘空间")
	}
	if err := s.apply(next); err != nil {
		if restore := s.store.save(old); restore != nil {
			return errors.New("网关配置失败且无法恢复存储，请检查磁盘并重启服务")
		}
		return errors.New("网关未能应用配置，请检查 80/443 端口是否被其他程序占用；原配置已保留")
	}
	s.publishRules()
	s.refreshChecks(old, next)
	s.stats.retain(next.Sites)
	return nil
}

func discoverIP(ctx context.Context) (Settings, error) {
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.ipify.org", nil)
	response, err := client.Do(req)
	if err != nil {
		return Settings{}, err
	}
	defer response.Body.Close()
	b, err := io.ReadAll(io.LimitReader(response.Body, 128))
	if err != nil || response.StatusCode != 200 {
		return Settings{}, errors.New("IP discovery failed")
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return Settings{}, errors.New("invalid public IP")
	}
	if ip.Is4() {
		return Settings{IPv4: ip.String()}, nil
	}
	return Settings{IPv6: ip.String()}, nil
}

func (s *Server) validSetupCode(code string) bool {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return s.store.state.SetupHash != "" && subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(s.store.state.SetupHash)) == 1
}

func (s *Server) discoverAPI(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	v, err := outside(s, func() (Settings, error) { return s.discovery(ctx) })
	if err != nil {
		writeError(w, 502, "暂时无法自动识别，请填写云服务器控制台显示的公网 IP")
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) stateRevision(r *http.Request) string {
	return fmt.Sprintf("%s-%d-%t-%s", s.logs.key, s.store.revision, s.sec.Secret != "", s.clientIP(r))
}
