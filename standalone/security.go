package standalone

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/pquerna/otp/totp"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

// Security belongs to this installation. Portable site backups never contain
// second factors, device history, delivery credentials, or audit records.
type securityState struct {
	Entry       string
	Secret      string
	LastStep    int64
	Recovery    []string
	Known       []knownDevice
	ReadThrough uint64
	Delivery    deliveryConfig
}
type knownDevice struct{ Fingerprint, IP string }
type enrollment struct {
	Secret string
	Until  time.Time
}
type device struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	IP       string    `json:"ip"`
	Login    time.Time `json:"login"`
	LastSeen time.Time `json:"last_seen"`
	Until    time.Time `json:"until"`
	Current  bool      `json:"current"`
}
type credentials struct {
	Password string `json:"current_password"`
	OTP      string `json:"otp"`
}

const securityKey = "leap/security/v1"

func (s *Server) readSecurity() error {
	return s.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("security"))
		if b == nil {
			return nil
		}
		raw, err := s.store.open(Account{ID: securityKey, Sealed: string(b.Get([]byte("settings")))})
		if err != nil || json.Unmarshal([]byte(raw), &s.sec) != nil {
			return errors.New("无法读取本机安全设置，已停止启动")
		}
		return nil
	})
}
func (s *Server) saveSecurity(next securityState) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	value := s.store.seal(securityKey, string(raw))
	if err = s.store.db.Update(func(tx *bolt.Tx) error {
		b, e := tx.CreateBucketIfNotExists([]byte("security"))
		if e != nil {
			return e
		}
		return b.Put([]byte("settings"), []byte(value))
	}); err != nil {
		return errors.New("安全设置未保存，请检查磁盘空间")
	}
	s.sec = next
	return nil
}

func digest(value string) string {
	hash := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(hash[:])
}
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	// Only the local Caddy admin proxy supplies the last forwarded address.
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return "unknown"
	}
	if s.adminDomain() != "" && peer.IsLoopback() && strings.EqualFold(strings.Split(r.Host, ":")[0], s.adminDomain()) {
		parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if ip, e := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); e == nil {
			return ip.Unmap().String()
		}
	}
	return peer.Unmap().String()
}
func deviceName(ua string) string {
	browser, platform := "其他浏览器", "其他系统"
	for _, v := range [][2]string{{"Edg/", "Edge"}, {"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"}, {"Chrome/", "Chrome"}, {"CriOS/", "Chrome"}, {"Safari/", "Safari"}} {
		if strings.Contains(ua, v[0]) {
			browser = v[1]
			break
		}
	}
	for _, v := range [][2]string{{"Android", "Android"}, {"iPhone", "iOS"}, {"iPad", "iPadOS"}, {"Macintosh", "macOS"}, {"Windows", "Windows"}, {"Linux", "Linux"}} {
		if strings.Contains(ua, v[0]) {
			platform = v[1]
			break
		}
	}
	return browser + " · " + platform
}

func (s *Server) rememberDevice(w http.ResponseWriter, r *http.Request, secure bool) string {
	cookie, _ := r.Cookie("leap_device")
	var id string
	if cookie != nil && len(cookie.Value) == 32 {
		id = cookie.Value
	}
	if id == "" {
		id = randomID(24)
	}
	http.SetCookie(w, &http.Cookie{Name: "leap_device", Value: id, Path: "/", MaxAge: 180 * 86400, SameSite: http.SameSiteStrictMode, HttpOnly: true, Secure: secure})
	fingerprint := digest(id + "|" + deviceName(r.UserAgent()))
	ip := s.clientIP(r)
	reason := "新设备登录"
	next := s.sec
	next.Known = []knownDevice{{fingerprint, ip}}
	for _, v := range s.sec.Known {
		if v.Fingerprint == fingerprint {
			reason = ""
			if v.IP != ip {
				reason = "登录 IP 发生变化"
			}
		} else if len(next.Known) < 40 {
			next.Known = append(next.Known, v)
		}
	}
	if len(s.sec.Known) == 0 && r.URL.Path == "/api/setup" {
		reason = ""
	}
	if err := s.saveSecurity(next); err != nil {
		s.logs.service.add(logEntry{Level: "error", Message: "设备识别信息保存失败"})
	}
	return reason
}

func validStep(secret, code string, now time.Time, last int64) int64 {
	if len(code) != 6 {
		return 0
	}
	for _, skew := range []int64{0, -1, 1} {
		step := now.Unix()/30 + skew
		if step <= last {
			continue
		}
		want, err := totp.GenerateCode(secret, time.Unix(step*30, 0))
		if err == nil && subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
			return step
		}
	}
	return 0
}
func recoveryCodes(next *securityState) []string {
	next.Recovery = nil
	codes := make([]string, 8)
	for i := range codes {
		codes[i] = randomID(12)
		next.Recovery = append(next.Recovery, digest(codes[i]))
	}
	return codes
}
func (s *Server) verifyFactor(r *http.Request, input string) error {
	if s.sec.Secret == "" {
		return nil
	}
	next := s.sec
	code := strings.TrimSpace(input)
	step := validStep(next.Secret, code, time.Now(), next.LastStep)
	if step != 0 {
		next.LastStep = step
		return s.saveSecurity(next)
	}
	hash := digest(code)
	for i, v := range next.Recovery {
		if subtle.ConstantTimeCompare([]byte(hash), []byte(v)) == 1 {
			next.Recovery = slices.Delete(slices.Clone(next.Recovery), i, i+1)
			if err := s.saveSecurity(next); err != nil {
				return err
			}
			s.securityAlert(r, "已使用一次性恢复码")
			return nil
		}
	}
	return errors.New("验证码无效或已使用，请等待下一组验证码，或使用恢复码")
}
func (s *Server) reauth(w http.ResponseWriter, r *http.Request, c credentials) bool {
	if s.limited(r) {
		writeError(w, 429, "尝试次数过多，请十分钟后重试")
		return false
	}
	if bcrypt.CompareHashAndPassword([]byte(s.store.state.Password), []byte(c.Password)) != nil {
		writeError(w, 403, "当前管理员密码不正确")
		return false
	}
	if err := s.verifyFactor(r, c.OTP); err != nil {
		writeError(w, 403, err.Error())
		return false
	}
	delete(s.attempts, s.clientIP(r))
	return true
}

func (s *Server) factorAPI(w http.ResponseWriter, r *http.Request, action string, current session) {
	var in struct {
		credentials
		Code string `json:"code"`
	}
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	pending := current.Pending
	if action == "enable" {
		if s.sec.Secret != "" || pending == nil || time.Now().After(pending.Until) {
			writeError(w, 409, "绑定已失效，请重新开始")
			return
		}
		if s.limited(r) {
			writeError(w, 429, "尝试次数过多，请稍后重试")
			return
		}
	} else if !s.reauth(w, r, in.credentials) {
		return
	}
	next := s.sec
	switch action {
	case "enroll":
		if next.Secret != "" {
			writeError(w, 409, "二步验证已开启")
			return
		}
		host := r.Host
		if name, _, e := net.SplitHostPort(host); e == nil {
			host = name
		}
		host = strings.ReplaceAll(host, ":", "-")
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "leap", AccountName: "admin@" + host})
		if err != nil {
			writeError(w, 500, "无法生成验证密钥")
			return
		}
		img, err := key.Image(256, 256)
		var b bytes.Buffer
		if err != nil || png.Encode(&b, img) != nil {
			writeError(w, 500, "无法生成二维码")
			return
		}
		current.Pending = &enrollment{key.Secret(), time.Now().Add(10 * time.Minute)}
		c, _ := r.Cookie("gateway_session")
		s.sessions[c.Value] = current
		writeJSON(w, 200, map[string]string{"secret": key.Secret(), "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())})
		return
	case "enable":
		step := validStep(pending.Secret, strings.TrimSpace(in.Code), time.Now(), 0)
		if step == 0 {
			writeError(w, 400, "验证码不正确，请检查手机时间")
			return
		}
		next.Secret = pending.Secret
		next.LastStep = step
	case "disable", "regenerate":
		if next.Secret == "" {
			writeError(w, 409, "二步验证尚未开启")
			return
		}
		if action == "disable" {
			next.Secret = ""
			next.LastStep = 0
			next.Recovery = nil
		}
	default:
		writeError(w, 404, "未知操作")
		return
	}
	var codes []string
	if next.Secret != "" {
		codes = recoveryCodes(&next)
	}
	if err := s.saveSecurity(next); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if action == "disable" {
		s.securityAlert(r, "二步验证已关闭")
	}
	clear(s.sessions)
	delete(s.attempts, s.clientIP(r))
	v := s.newSession(w, r)
	writeJSON(w, 200, map[string]any{"csrf": v.CSRF, "codes": codes})
}

func (s *Server) devices(current session) []device {
	rows := []device{}
	for token, v := range s.sessions {
		if time.Now().After(v.Until) {
			delete(s.sessions, token)
			continue
		}
		d := v.device
		d.Current = d.ID == current.ID
		rows = append(rows, d)
	}
	slices.SortFunc(rows, func(a, b device) int { return b.LastSeen.Compare(a.LastSeen) })
	return rows
}
func (s *Server) revoke(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		ID string `json:"id"`
	}
	if err := decode(w, r, &input); err != nil || input.ID == "" {
		writeError(w, 400, "请选择登录设备")
		return
	}
	n := 0
	for token, v := range s.sessions {
		if input.ID == "all" || (v.ID != current.ID && (input.ID == "others" || input.ID == v.ID)) {
			delete(s.sessions, token)
			n++
		}
	}
	if n == 0 && input.ID != "others" {
		writeError(w, 404, "该设备已下线或是当前设备")
		return
	}
	if input.ID == "all" {
		auditObject(w, "全部登录会话", n)
		http.SetCookie(w, &http.Cookie{Name: "gateway_session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	} else {
		auditObject(w, "其他登录会话", n)
	}
	writeJSON(w, 200, map[string]int{"count": n})
}

// The credentials accompany exactly one mutation. No elevated session or
// reusable client-side approval is issued. Missing credentials only request
// a prompt; a bad password/OTP still counts against the normal rate limit.
func (s *Server) confirmMutation(w http.ResponseWriter, r *http.Request, c credentials, action string) bool {
	if c.Password == "" {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"error": "此操作需要重新验证管理员身份", "action": action, "mfa": s.sec.Secret != "",
		})
		return false
	}
	return s.reauth(w, r, c)
}

func (s *Server) confirmOnly(w http.ResponseWriter, r *http.Request, action string) bool {
	var c credentials
	if r.Body != nil && r.ContentLength != 0 {
		if err := decode(w, r, &c); err != nil {
			writeError(w, 400, err.Error())
			return false
		}
	}
	return s.confirmMutation(w, r, c, action)
}
