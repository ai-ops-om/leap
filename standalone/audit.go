package standalone

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

const auditLimit = 2000

type auditEntry struct {
	ID     uint64    `json:"id"`
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Object string    `json:"object,omitempty"`
	IP     string    `json:"ip,omitempty"`
	Device string    `json:"device,omitempty"`
	Result string    `json:"result"`
	Alert  bool      `json:"alert"`
}

type auditedResponse struct {
	http.ResponseWriter
	entry  auditEntry
	status int
}

func (w *auditedResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func auditObject(w http.ResponseWriter, label string, count int) {
	if a, ok := w.(*auditedResponse); ok {
		a.entry.Object = short(label, 160)
		if count > 0 {
			a.entry.Object += fmt.Sprintf("（%d 项）", count)
		}
	}
}

func auditAction(r *http.Request) string {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch path {
	case "/api/login":
		return "管理员登录"
	case "/api/logout":
		return "退出登录"
	case "/api/setup":
		return "首次设置"
	case "/api/setup/discover", "/api/discover":
		return "识别公网 IP"
	case "/api/backup":
		return "导出加密备份"
	case "/api/restore":
		return "恢复备份"
	case "/api/password":
		return "修改登录密码"
	case "/api/admin-ips":
		return "修改后台 IP 白名单"
	case "/api/admin-access":
		return "修改后台访问保护"
	case "/api/health":
		return "检查站点健康状态"
	case "/api/admin-entry":
		if r.Method == http.MethodDelete {
			return "停用安全入口"
		}
		return "修改安全入口"
	case "/api/admin-https":
		if r.Method == http.MethodDelete {
			return "停用后台 HTTPS"
		}
		return "配置后台 HTTPS"
	case "/api/settings":
		return "修改服务器 IP"
	case "/api/update":
		return "请求更新服务"
	case "/api/sites":
		return "创建站点"
	case "/api/accounts":
		return "添加 DNS 账号"
	case "/api/groups":
		return "管理站点分组"
	case "/api/batch":
		return "批量管理站点"
	case "/api/security/enroll":
		return "申请绑定验证器"
	case "/api/security/enable":
		return "开启二步验证"
	case "/api/security/disable":
		return "关闭二步验证"
	case "/api/security/regenerate":
		return "重新生成恢复码"
	case "/api/security/revoke":
		return "强制下线"
	case "/api/security/delivery":
		return "修改通知与备份设置"
	case "/api/security/test":
		return "测试通知渠道"
	case "/api/security/send":
		return "请求发送备份"
	case "/api/security/read":
		return "确认安全提醒"
	}
	if strings.HasPrefix(path, "/api/sites/") {
		if r.Method == "DELETE" {
			return "删除站点"
		}
		if strings.HasSuffix(path, "/history") {
			return "回滚站点配置"
		}
		if strings.HasSuffix(path, "/sync") {
			return "同步站点解析"
		}
		if strings.HasSuffix(path, "/check") {
			return "检查站点解析"
		}
		return "修改站点"
	}
	if strings.HasPrefix(path, "/api/accounts/") {
		if r.Method == "DELETE" {
			return "删除 DNS 账号"
		}
		if strings.HasSuffix(path, "/cleanup") {
			return "清理遗留解析"
		}
		return "修改 DNS 账号"
	}
	return "管理操作"
}

func (s *Server) startAudit(w http.ResponseWriter, r *http.Request, authenticated bool) *auditedResponse {
	actor := "admin"
	if !authenticated {
		actor = "未登录"
	}
	e := auditEntry{Action: auditAction(r), Actor: actor, IP: s.clientIP(r), Device: deviceName(r.UserAgent())}
	for _, site := range s.store.state.Sites {
		if strings.HasPrefix(r.URL.Path+"/", "/api/sites/"+site.ID+"/") {
			e.Object = site.Domain
			break
		}
	}
	for _, a := range s.store.state.Accounts {
		if strings.HasPrefix(r.URL.Path+"/", "/api/accounts/"+a.ID+"/") {
			e.Object = a.Provider + " · " + a.Name
			break
		}
	}
	return &auditedResponse{ResponseWriter: w, entry: e}
}

func (s *Server) finishAudit(w *auditedResponse) {
	e := w.entry
	if w.status == http.StatusPreconditionRequired {
		return
	}
	if w.status == 429 {
		return
	} // a single threshold alert covers throttled attempts
	if e.Result == "" {
		e.Result = "成功"
	}
	if w.status >= 400 || w.status == 0 {
		e.Result = "失败"
	}
	if e.Action == "管理员登录" {
		if w.status == 202 {
			return
		} // first factor only
		if w.status == 200 {
			e.Actor = "admin"
		}
	}
	if e.Action == "首次设置" && w.status == 200 {
		e.Actor = "admin"
	}
	if w.status == 202 {
		e.Result = "已提交"
	}
	s.audit(e)
}

// Only allowlisted fields reach the journal. Never record request/response bodies,
// arbitrary paths, raw user agents, passwords, one-time codes or session values.
func (s *Server) audit(e auditEntry) {
	e.At = time.Now().UTC()
	expiredUnread := false
	err := s.store.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("audit"))
		if err != nil {
			return err
		}
		id, err := b.NextSequence()
		if err != nil {
			return err
		}
		e.ID = id
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if err = b.Put(binary.BigEndian.AppendUint64(nil, id), raw); err != nil {
			return err
		}
		if id > auditLimit {
			key := binary.BigEndian.AppendUint64(nil, id-auditLimit)
			var expired auditEntry
			if id-auditLimit > s.sec.ReadThrough && json.Unmarshal(b.Get(key), &expired) == nil {
				expiredUnread = expired.Alert
			}
			return b.Delete(key)
		}
		return nil
	})
	if err != nil {
		log.Print("安全审计写入失败，请检查数据目录")
		return
	}
	if expiredUnread && s.unread > 0 {
		s.unread--
	}
	if e.Alert {
		s.unread++
		if s.unread > auditLimit {
			s.unread = auditLimit
		}
		s.lastAlert = e.ID
	}
}

func (s *Server) readAudit(limit int) []auditEntry {
	return s.auditSince(limit, 0)
}

func (s *Server) auditSince(limit int, after uint64) []auditEntry {
	events := []auditEntry{}
	_ = s.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("audit"))
		if b == nil {
			return nil
		}
		c := b.Cursor()
		for k, v := c.Last(); k != nil && len(events) < limit; k, v = c.Prev() {
			if binary.BigEndian.Uint64(k) <= after {
				break
			}
			var e auditEntry
			if json.Unmarshal(v, &e) == nil {
				events = append(events, e)
			}
		}
		return nil
	})
	return events
}

func (s *Server) securityAlert(r *http.Request, action string) {
	e := auditEntry{Action: action, Actor: "admin", IP: s.clientIP(r), Device: deviceName(r.UserAgent()), Result: "提醒", Alert: true}
	if action == "连续登录失败" {
		e.Actor = "未登录"
	}
	s.audit(e)
	s.enqueueAlert(e)
}

func (s *Server) acknowledge(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID uint64 `json:"id"`
	}
	if decode(w, r, &in) != nil || in.ID != s.lastAlert {
		writeError(w, 409, "提醒已变化，请刷新后再确认")
		return
	}
	next := s.sec
	next.ReadThrough = s.lastAlert
	if err := s.saveSecurity(next); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.unread = 0
	writeJSON(w, 200, map[string]bool{"ok": true})
}
