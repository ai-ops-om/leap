package standalone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// This protocol is never registered on the management HTTP server. One
// request per local connection, authenticated using kernel peer credentials.
type LocalCommand struct {
	FromSSH bool `json:",omitempty"`
	Action  string
	IP      string
	TTL     time.Duration
	Secret  string
	Version string
}
type LocalResult struct {
	Message string
	Version string
	Backup  []byte
	Error   string
}

func peerUID(c *net.UnixConn) (uint32, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid uint32
	var peerErr error
	if err = raw.Control(func(fd uintptr) { uid, peerErr = socketUID(int(fd)) }); err != nil {
		return 0, err
	}
	return uid, peerErr
}

func controlPath(dir string) string { return filepath.Join(dir, "control.sock") }

// The service already holds the exclusive database lock. Clean up only a
// stale Unix socket, never an unrelated file, symlink, or active listener.
func (s *Server) StartControl() (func(), error) {
	path := controlPath(s.store.dir)
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("control.sock 不是套接字，已保留原文件")
		}
		c, e := net.DialTimeout("unix", path, time.Second)
		if e == nil {
			c.Close()
			return nil, errors.New("本机管理已启动")
		}
		if !errors.Is(e, syscall.ECONNREFUSED) {
			return nil, e
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	slots := make(chan struct{}, 4)
	wg.Go(func() {
		for {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				wg.Go(func() {
					defer func() { <-slots }()
					defer c.Close()
					stop := context.AfterFunc(ctx, func() { c.Close() })
					defer stop()
					s.serveControl(ctx, c)
				})
			default:
				c.Close()
			}
		}
	})
	return func() { cancel(); ln.Close(); wg.Wait() }, nil
}

func (s *Server) serveControl(ctx context.Context, c *net.UnixConn) {
	uid, err := peerUID(c)
	if err != nil || (uid != 0 && uid != uint32(os.Geteuid())) {
		return
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	dec := json.NewDecoder(io.LimitReader(c, 4096))
	dec.DisallowUnknownFields()
	var req LocalCommand
	if dec.Decode(&req) != nil || ctx.Err() != nil {
		return
	}
	reply := s.executeLocal(ctx, uid, req)
	c.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_ = json.NewEncoder(c).Encode(reply)
}

func RunLocal(dir string, req LocalCommand) (LocalResult, error) {
	path := controlPath(dir)
	var reply LocalResult
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm()&0077 != 0 {
		return reply, fmt.Errorf("无法使用本机管理接口 %s，请确认服务已升级并运行、数据目录正确且使用 sudo 或服务用户", path)
	}
	c, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		return reply, errors.New("无法连接本机 Leap，请检查服务状态和数据目录")
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	if err = json.NewEncoder(c).Encode(req); err != nil {
		return reply, errors.New("本机命令未发送，请检查权限")
	}
	if err = json.NewDecoder(io.LimitReader(c, 2*backupLimit)).Decode(&reply); err != nil {
		return reply, errors.New("未收到完整结果，请检查本机权限和服务状态，核对结果后再试")
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

var localActions = map[string]string{
	"status": "查看运行状态", "url": "查看后台地址", "list-ips": "查看 IP 白名单", "allow-ip": "添加白名单 IP",
	"remove-ip": "移除白名单 IP", "reset-password": "重置管理员密码", "reset-mfa": "重置二步验证",
	"restore-port": "恢复管理端口", "backup": "导出加密备份", "check-update": "检查更新",
	"update": "请求更新服务", "db-check": "检查数据库", "db-snapshot": "创建数据库快照",
}

func (s *Server) executeLocal(ctx context.Context, uid uint32, in LocalCommand) (result LocalResult) {
	label, ok := localActions[in.Action]
	if !ok {
		return LocalResult{Error: "未知的本机管理命令"}
	}
	// Keep lock ordering consistent with the web API. Read-only status is
	// available even while a provider operation holds the configuration lock.
	switch in.Action {
	case "status", "url", "list-ips", "check-update", "db-check":
	case "backup":
		s.configMu.RLock()
		defer s.configMu.RUnlock()
	default:
		s.configMu.Lock()
		defer s.configMu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	event := auditEntry{Actor: fmt.Sprintf("本机 UID %d", uid), Action: label, Result: "成功"}
	defer func() {
		if result.Error != "" {
			event.Result = "失败"
		}
		s.audit(event)
	}()
	if ctx.Err() != nil {
		return LocalResult{Error: "服务正在停止"}
	}
	v := s.store.state
	cfg := s.options.adminConfig(v)
	if v.Password == "" && in.Action != "status" && in.Action != "url" {
		return LocalResult{Error: "请先完成管理员初始化"}
	}
	var err error
	switch in.Action {
	case "status":
		result.Message = fmt.Sprintf("Leap %s 正在运行（PID %d）\n站点 %d 个 · DNS 账号 %d 个\n管理监听 %s\n%s · %s", s.options.Version, os.Getpid(), len(v.Sites), len(v.Accounts), adminBind(s.options.AdminListen, cfg.LocalOnly), switchLabel("隐身模式", cfg.Stealth), switchLabel("二步验证", s.sec.Secret != ""))
	case "url":
		path := s.sec.Entry + "/"
		if cfg.Domain != "" && !s.options.HTTPOnly {
			host := cfg.Domain
			if s.options.HTTPSPort != 443 {
				host = fmt.Sprintf("%s:%d", host, s.options.HTTPSPort)
			}
			result.Message = "后台地址 https://" + host + path
		} else {
			host, port, _ := net.SplitHostPort(adminBind(s.options.AdminListen, cfg.LocalOnly))
			if host == "" || net.ParseIP(host).IsUnspecified() {
				host = v.Settings.IPv4
				if host == "" {
					host = v.Settings.IPv6
				}
				if host == "" {
					host = "服务器IP"
				}
			}
			result.Message = "后台地址 http://" + net.JoinHostPort(host, port) + path
		}
	case "list-ips":
		result.Message = s.listIPs(time.Now())
	case "allow-ip", "remove-ip":
		event.Object, _ = canonicalAdminIP(in.IP)
		if in.FromSSH {
			event.Object += " · SSH 自动识别"
			addr, e := netip.ParseAddr(in.IP)
			if in.Action != "allow-ip" || e != nil || !routable(addr, v.Settings) {
				return LocalResult{Error: "SSH 来源不是可用公网 IP 或与服务器 IP 相同，未修改白名单"}
			}
		}
		if in.TTL > 0 {
			event.Object += " · 临时 " + in.TTL.String()
		}
		result.Message, err = s.changeIP(in.Action, in.IP, in.TTL, time.Now())
	case "reset-password":
		var hash string
		hash, err = outside(s, func() (string, error) { return hashPassword(in.Secret) })
		if err == nil {
			v.Password = hash
			if err = s.store.save(v); err == nil {
				clear(s.sessions)
				clear(s.attempts)
				s.securityAlertLocal("管理员密码已在本机重置")
				result.Message = "管理员密码已重置，所有设备已下线"
			}
		}
	case "reset-mfa":
		if s.sec.Secret == "" {
			return LocalResult{Message: "二步验证未开启"}
		}
		next := s.sec
		next.Secret, next.LastStep, next.Recovery = "", 0, nil
		if err = s.saveSecurity(next); err == nil {
			clear(s.sessions)
			s.securityAlertLocal("二步验证已在本机重置")
			result.Message = "二步验证和原恢复码已失效，所有设备已下线。请登录后重新绑定"
		}
	case "restore-port":
		if s.listener == nil || onlyLoopback(s.options.AdminListen) {
			return LocalResult{Error: "启动参数未提供外部监听地址"}
		}
		if cfg.LocalOnly {
			if err = s.listener.switchBind(false); err != nil {
				break
			}
		}
		v.AdminHTTPS.LocalOnly = false
		v.AdminHTTPS.Stealth = false
		err = s.commit(v)
		if err != nil && cfg.LocalOnly {
			if e := s.listener.switchBind(true); e != nil {
				return LocalResult{Error: "恢复失败，请检查监听地址和服务日志"}
			}
		}
		if err == nil {
			s.securityAlertLocal("管理端口已在本机恢复")
		}
		result.Message = "已恢复启动参数指定的管理端口，隐身模式已停用"
	case "backup":
		snapshot := copyState(v)
		result.Backup, err = outside(s, func() ([]byte, error) { return s.packBackup(in.Secret, snapshot) })
	case "db-check":
		_, err = outside(s, func() (struct{}, error) { return struct{}{}, checkDB(s.store.db) })
		result.Message = "数据库完整性检查通过"
	case "db-snapshot":
		err = s.store.snapshot()
		result.Message = "已保存本机快照 gateway.pre-upgrade.db，下一次快照会替换它"
	case "check-update":
		result.Message, err = outside(s, func() (string, error) {
			if msg := s.updates.check(ctx, true); msg != "" {
				return "", errors.New(msg)
			}
			return "", nil
		})
		info := s.updates.info()
		if !info.Available {
			result.Message = "当前没有可安装的更新"
		} else if !info.Managed {
			result.Message = "最新版本 " + info.Latest + "，当前安装方式请手动升级"
		} else {
			result.Version = info.Latest
			result.Message = "可以从 " + info.Current + " 更新到 " + info.Latest
		}
	case "update":
		if releaseTag.MatchString(in.Version) {
			event.Object = in.Version
		}
		err = s.updates.queue(in.Version, s.store.snapshot)
		result.Message = "已提交更新，服务将自动重启"
	}
	if err != nil {
		return LocalResult{Error: err.Error()}
	}
	return result
}

func (s *Server) securityAlertLocal(action string) {
	e := auditEntry{Actor: "本机终端", Action: action, Device: "Leap CLI", IP: "本机", Alert: true, Result: "提醒"}
	s.audit(e)
	s.enqueueAlert(e)
}
