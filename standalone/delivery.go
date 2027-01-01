package standalone

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"
)

var backupZone = time.FixedZone("UTC+8", 8*3600)
var tgID = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)
var botKey = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{20,128}$`)

type deliveryOptions struct {
	Monitor  monitorOptions `json:"monitor"`
	Alerts   bool           `json:"alerts"`
	AlertID  string         `json:"alert_id"`
	Telegram bool           `json:"telegram"`
	BackupID string         `json:"backup_id"`
	Email    bool           `json:"email"`
	Host     string         `json:"host"`
	Port     int            `json:"port"`
	Username string         `json:"username"`
	From     string         `json:"from"`
	To       string         `json:"to"`
	At       string         `json:"at"`
}

type deliveryResult struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
	Success bool      `json:"success"`
}

type deliveryAttempt struct {
	Count int
	Next  time.Time
}

type deliveryConfig struct {
	Pending                                map[string]deliveryAttempt
	Options                                deliveryOptions
	BotToken, SMTPPassword, BackupPassword string
	LastDay                                string
	Results                                map[string]deliveryResult
}

type deliveryInput struct {
	credentials
	Options        deliveryOptions `json:"options"`
	BotToken       string          `json:"bot_token"`
	SMTPPassword   string          `json:"smtp_password"`
	BackupPassword string          `json:"backup_password"`
	Channel        string          `json:"channel"`
}

func (c deliveryConfig) enabled() bool { return c.Options.Telegram || c.Options.Email }
func (s *Server) deliveryInfo() map[string]any {
	d := s.sec.Delivery
	o := d.Options
	if o.At == "" {
		o.At = "03:00"
	}
	if o.Port == 0 {
		o.Port = 465
	}
	return map[string]any{"options": o, "has_bot": d.BotToken != "", "has_smtp": d.SMTPPassword != "", "has_password": d.BackupPassword != "", "results": d.Results, "running": s.jobs.running}
}

func validEmail(v string) bool {
	a, e := mail.ParseAddress(v)
	return e == nil && a.Address == v && len(v) <= 254 && !strings.ContainsAny(v, "\r\n")
}

func (c deliveryConfig) edited(in deliveryInput, now time.Time) (deliveryConfig, error) {
	o := in.Options
	o.Host = strings.ToLower(strings.TrimSpace(o.Host))
	o.From = strings.TrimSpace(o.From)
	o.To = strings.TrimSpace(o.To)
	o.Username = strings.TrimSpace(o.Username)
	o.BackupID = strings.TrimSpace(o.BackupID)
	o.AlertID = strings.TrimSpace(o.AlertID)
	if o.At == "" {
		o.At = "03:00"
	}
	if t, err := time.Parse("15:04", o.At); err != nil || t.Format("15:04") != o.At {
		return c, errors.New("每天发送时间请使用 HH:mm")
	}
	if in.BotToken != "" {
		c.BotToken = strings.TrimSpace(in.BotToken)
	}
	if o.Alerts || o.Telegram || o.Monitor.Notify {
		if !botKey.MatchString(c.BotToken) {
			return c, errors.New("请输入正确的 Telegram Bot Token")
		}
		if (o.Alerts || o.Monitor.Notify) && !tgID.MatchString(o.AlertID) || o.Telegram && !tgID.MatchString(o.BackupID) {
			return c, errors.New("请输入 Telegram 私聊的正整数 Chat ID，不支持群组或用户名")
		}
	} else {
		c.BotToken = ""
	}
	if o.Email {
		if in.SMTPPassword == "" && (c.Options.Host != o.Host || c.Options.Username != o.Username || c.Options.Port != o.Port) {
			return c, errors.New("更换邮件服务器或账号时请重新填写授权码")
		}
		if in.SMTPPassword != "" {
			c.SMTPPassword = in.SMTPPassword
		}
		host, err := normalizeDomain(o.Host)
		if err != nil || host != o.Host || o.Port != 465 && o.Port != 587 {
			return c, errors.New("请填写 SMTP 域名，并选择 465 或 587 端口")
		}
		if !validEmail(o.From) || !validEmail(o.To) {
			return c, errors.New("请填写有效的发件邮箱和单个收件邮箱")
		}
		if o.Username == "" || len(o.Username) > 254 || len(c.SMTPPassword) > 1024 || c.SMTPPassword == "" || strings.ContainsAny(o.Username+c.SMTPPassword, "\r\n\x00") {
			return c, errors.New("请检查 SMTP 用户名和授权码")
		}
	} else {
		c.SMTPPassword = ""
	}
	if o.Telegram || o.Email {
		if in.BackupPassword != "" {
			c.BackupPassword = in.BackupPassword
		}
		if len(c.BackupPassword) < 12 || len(c.BackupPassword) > 128 || c.BackupPassword == in.Password {
			return c, errors.New("请单独设置 12 至 128 字节的备份密码，不能与登录密码相同")
		}
	} else {
		c.BackupPassword = ""
	}
	if !c.enabled() || o.At != c.Options.At {
		local := now.In(backupZone)
		c.LastDay = ""
		if local.Format("15:04") >= o.At {
			c.LastDay = local.Format("2006-01-02")
		}
	}
	prior, current := c.Options, o
	prior.Monitor, current.Monitor = monitorOptions{}, monitorOptions{}
	prior.Alerts, current.Alerts = false, false
	prior.AlertID, current.AlertID = "", ""
	if prior != current || (in.BotToken != "" && o.Telegram) || in.SMTPPassword != "" || in.BackupPassword != "" {
		c.Pending = nil
		c.Results = nil
	}
	c.Options = o
	return c, nil
}

type deliveryJobs struct {
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	alerts   chan auditEntry
	running  bool // protected by Server.mu
	telegram func(context.Context, string, string, string, []byte) error
	email    func(context.Context, deliveryConfig, string, []byte) error
}

func (s *Server) startDelivery() {
	ctx, cancel := context.WithCancel(context.Background())
	j := &deliveryJobs{ctx: ctx, cancel: cancel, alerts: make(chan auditEntry, 16), telegram: sendTelegram, email: sendEmail}
	s.jobs = j
	j.wg.Add(1)
	go func() {
		defer j.wg.Done()
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case t := <-timer.C:
				s.schedule(t)
			case alert := <-j.alerts:
				s.mu.Lock()
				d := s.sec.Delivery
				s.mu.Unlock()
				if !d.Options.Alerts {
					continue
				}
				text := fmt.Sprintf("leap 安全提醒\n%s\n来源 %s · %s\n%s (UTC+8)", alert.Action, alert.IP, alert.Device, time.Now().In(backupZone).Format("2006-01-02 15:04:05"))
				err := j.telegram(ctx, d.BotToken, d.Options.AlertID, text, nil)
				s.mu.Lock()
				s.recordDelivery("alerts", "登录提醒", err, false)
				s.mu.Unlock()
			}
		}
	}()
}

func (j *deliveryJobs) close() { j.cancel(); j.wg.Wait() }
func (s *Server) enqueueAlert(e auditEntry) {
	if !s.sec.Delivery.Options.Alerts {
		return
	}
	select {
	case s.jobs.alerts <- e:
	default:
		s.audit(auditEntry{Actor: "系统", Action: "提醒队列已满", Result: "失败"})
	}
}

func (s *Server) recordDelivery(channel, label string, err error, scheduled bool) {
	next := s.sec
	ok := err == nil
	msg := "发送成功"
	if !ok {
		msg = "发送失败，请检查配置、网络和文件大小"
	}
	next.Delivery.Results = maps.Clone(next.Delivery.Results)
	if scheduled {
		next.Delivery.Pending = maps.Clone(next.Delivery.Pending)
		attempt := next.Delivery.Pending[channel]
		if ok || attempt.Count >= 4 {
			delete(next.Delivery.Pending, channel)
		} else {
			msg += "，将自动重试"
		}
	}
	if next.Delivery.Results == nil {
		next.Delivery.Results = map[string]deliveryResult{}
	}
	next.Delivery.Results[channel] = deliveryResult{time.Now().UTC(), label + " · " + msg, ok}
	if s.saveSecurity(next) != nil {
		s.logs.service.add(logEntry{Level: "error", Message: "发送记录保存失败"})
	}
	if scheduled {
		_, pending := next.Delivery.Pending[channel]
		if !pending {
			msg := ""
			if !ok {
				msg = "自动备份重试耗尽，请核对接收渠道"
			}
			s.condition("backup", channel, msg)
			s.saveMonitor()
		}
	}
	s.audit(auditEntry{Actor: "系统", Action: label, Object: map[string]string{"monitor": "Telegram 监控", "alerts": "Telegram 提醒", "telegram": "Telegram 备份", "email": "邮件"}[channel], Result: msg})
}

func (s *Server) schedule(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	local := now.In(backupZone)
	day := local.Format("2006-01-02")
	d := s.sec.Delivery
	if s.store.state.Password == "" || !d.enabled() || s.jobs.running {
		return
	}
	next := s.sec
	pending := maps.Clone(d.Pending)
	if day > d.LastDay && local.Format("15:04") >= d.Options.At {
		next.Delivery.LastDay = day
		pending = map[string]deliveryAttempt{}
		if d.Options.Telegram {
			pending["telegram"] = deliveryAttempt{}
		}
		if d.Options.Email {
			pending["email"] = deliveryAttempt{}
		}
	}
	// Reserve each due channel before sending. A crash between dispatch and
	// acknowledgement leaves a bounded retry, not a permanent missed day.
	due := map[string]bool{}
	delays := [...]time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour}
	for channel, a := range pending {
		if now.Before(a.Next) {
			continue
		}
		if a.Count >= 4 {
			delete(pending, channel)
			continue
		}
		a.Next = now.Add(delays[min(a.Count, len(delays)-1)])
		a.Count++
		pending[channel] = a
		due[channel] = true
	}
	if len(due) == 0 && len(pending) == len(d.Pending) {
		return
	}
	next.Delivery.Pending = pending
	if s.saveSecurity(next) != nil || len(due) == 0 {
		return
	}
	s.runDelivery("", "定时备份", due)
}

// Called with s.mu held. Export a consistent snapshot, but never hold the
// admin lock while waiting for Telegram or SMTP.
func (s *Server) runDelivery(test, label string, due map[string]bool) {
	d := s.sec.Delivery
	j := s.jobs
	j.running = true
	j.wg.Add(1)
	go func() {
		defer j.wg.Done()
		defer func() { s.mu.Lock(); j.running = false; s.mu.Unlock() }()
		var data []byte
		var err error
		msg := "leap 测试消息，接收渠道已连接。"
		if test == "" {
			s.configMu.RLock()
			s.mu.Lock()
			snapshot := copyState(s.store.state)
			s.mu.Unlock()
			data, err = s.packBackup(d.BackupPassword, snapshot)
			s.configMu.RUnlock()
			msg = "leap 加密备份 · " + time.Now().In(backupZone).Format("2006-01-02 15:04") + " (UTC+8)"
		}
		for _, channel := range []string{"alerts", "telegram", "email"} {
			if (due != nil && !due[channel]) || (test != "" && test != channel) {
				continue
			}
			if test == "" && (channel == "alerts" || channel == "telegram" && !d.Options.Telegram || channel == "email" && !d.Options.Email) {
				continue
			}
			deliveryErr := err
			if deliveryErr == nil {
				if channel == "email" {
					deliveryErr = j.email(j.ctx, d, msg, data)
				} else {
					id := d.Options.BackupID
					if channel == "alerts" || channel == "monitor" {
						id = d.Options.AlertID
					}
					deliveryErr = j.telegram(j.ctx, d.BotToken, id, msg, data)
				}
			}
			s.mu.Lock()
			s.recordDelivery(channel, label, deliveryErr, due != nil)
			s.mu.Unlock()
		}
	}()
}

func (s *Server) deliveryAPI(w http.ResponseWriter, r *http.Request, action string) {
	var in deliveryInput
	if decode(w, r, &in) != nil {
		writeError(w, 400, "请检查发送设置")
		return
	}
	if s.jobs.running {
		writeError(w, 409, "请等待当前发送任务完成")
		return
	}
	if action == "delivery" {
		if !s.reauth(w, r, in.credentials) {
			return
		}
		old := s.sec.Delivery
		d, err := old.edited(in, time.Now())
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		next := s.sec
		next.Delivery = d
		if err = s.saveSecurity(next); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		s.resetMonitor(old)
		writeJSON(w, 200, s.deliveryInfo())
		return
	}
	d := s.sec.Delivery
	if action == "test" {
		if !map[string]bool{"monitor": d.Options.Monitor.Notify, "telegram": d.Options.Telegram, "alerts": d.Options.Alerts, "email": d.Options.Email}[in.Channel] {
			writeError(w, 400, "请先保存对应渠道")
			return
		}
		s.runDelivery(in.Channel, "测试消息", nil)
	} else {
		if !d.enabled() {
			writeError(w, 400, "请先启用 Telegram 或邮件备份")
			return
		}
		if !s.reauth(w, r, in.credentials) {
			return
		}
		s.runDelivery("", "立即备份", nil)
	}
	writeJSON(w, 202, map[string]bool{"queued": true})
}
