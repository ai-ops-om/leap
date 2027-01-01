package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/ai-ops-om/leap/standalone"
)

const managementHelp = `用法：sudo leap <命令> [--data-dir 数据目录]

  manage                      中文交互菜单
  status                      服务状态
  url                         查看后台地址及安全入口
  list-ips                    查看白名单
  allow-ip                    自动放行本次 SSH 登录的公网 IP
  allow-ip --ttl 30m          自动放行本次 SSH 来源 30 分钟
  allow-ip <IP>               手动永久添加 IPv4 或 IPv6
  allow-ip <IP> --ttl 30m     手动临时放行，可指定 30m、2h 等
  remove-ip <IP>              移除永久或临时地址
  reset-password              重置管理员密码
  reset-mfa                   关闭二步验证并作废恢复码
  restore-port                恢复管理监听并停用隐身模式
  backup [文件.gwb]           下载加密备份，默认保存到当前目录
  update                      检查版本并确认更新
  db-check                    检查数据库完整性
  db-snapshot                 保存本机数据库快照

公网 IP 变化时只需使用 allow-ip。无需重启或打开公网 8080。`

type terminal struct {
	dir   string
	input *bufio.Reader
	out   io.Writer
}

func runManagement(args []string) error {
	dir := "/var/lib/leap"
	if os.Geteuid() != 0 {
		dir = "./gateway-data"
	}
	var rest []string
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--data-dir":
			i++
			if i >= len(args) {
				return errors.New("请指定数据目录")
			}
			dir = args[i]
		case strings.HasPrefix(args[i], "--data-dir="):
			dir = strings.TrimPrefix(args[i], "--data-dir=")
		case args[i] == "--help" || args[i] == "-h":
			fmt.Println(managementHelp)
			return nil
		default:
			rest = append(rest, args[i])
		}
	}
	if dir == "" {
		return errors.New("数据目录不能为空")
	}
	t := terminal{dir: dir, input: bufio.NewReader(os.Stdin), out: os.Stdout}
	switch args[0] {
	case "help":
		fmt.Println(managementHelp)
		return nil
	case "manage":
		if len(rest) != 0 {
			return errors.New(managementHelp)
		}
		return t.menu()
	default:
		return t.run(args[0], rest)
	}
}

func (t *terminal) read(prompt string) (string, error) {
	fmt.Fprint(t.out, prompt)
	line, err := t.input.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (t *terminal) confirm(text string) error {
	v, err := t.read(text + "\n输入 YES 确认，其他输入取消：")
	if err != nil {
		return err
	}
	if v != "YES" {
		return errors.New("已取消")
	}
	return nil
}

func (t *terminal) password(label string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("请在交互式终端中输入密码")
	}
	read := func(prompt string) (string, error) {
		fmt.Fprint(t.out, prompt)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(t.out)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	a, err := read(label + "（至少 12 个字节）：")
	if err != nil {
		return "", err
	}
	b, err := read("再次输入：")
	if err != nil {
		return "", err
	}
	if a != b {
		return "", errors.New("两次输入不一致")
	}
	if len(a) < 12 {
		return "", errors.New("密码太短")
	}
	return a, nil
}

func ipArgs(args []string) (string, time.Duration, error) {
	var ip string
	var ttl time.Duration
	for i := 0; i < len(args); i++ {
		v := args[i]
		if v == "--ttl" || strings.HasPrefix(v, "--ttl=") {
			if ttl != 0 {
				return "", 0, errors.New("请只填写一次时长")
			}
			if v == "--ttl" {
				i++
				if i >= len(args) {
					return "", 0, errors.New("请提供时长，例如 30m")
				}
				v = args[i]
			} else {
				v = strings.TrimPrefix(v, "--ttl=")
			}
			d, err := time.ParseDuration(v)
			if err != nil || d < time.Second || d > 30*24*time.Hour {
				return "", 0, errors.New("时长应为 1 秒至 30 天，例如 30m 或 2h")
			}
			ttl = d
		} else if ip == "" && strings.TrimSpace(v) != "" && !strings.HasPrefix(v, "-") {
			ip = v
		} else {
			return "", 0, errors.New("用法：leap allow-ip [IP] [--ttl 30m]")
		}
	}
	return ip, ttl, nil
}

func (t *terminal) run(action string, args []string) error {
	return t.runWithSSH(action, args, "")
}
func (t *terminal) runWithSSH(action string, args []string, detected string) error {
	req := standalone.LocalCommand{Action: action}
	if len(args) > 0 && action != "backup" && action != "allow-ip" && action != "remove-ip" {
		return errors.New("此命令不接受其他参数，使用 leap help 查看用法")
	}
	var err error
	var path string
	switch action {
	case "allow-ip", "remove-ip":
		req.IP, req.TTL, err = ipArgs(args)
		if err != nil {
			return err
		}
		if action == "remove-ip" && (req.TTL != 0 || req.IP == "") {
			return errors.New("用法：leap remove-ip <IP>")
		}
		if req.IP == "" {
			if detected == "" {
				detected, err = currentSSHIP()
				if err != nil {
					return err
				}
			}
			req.IP = detected
			req.FromSSH = true
			fmt.Fprintln(t.out, "已识别当前 SSH 来源 IP", req.IP)
		}
	case "url", "list-ips", "status", "db-check":
	case "db-snapshot":
		err = t.confirm("将替换本机上一次升级快照。")
	case "reset-password":
		if err = t.confirm("将重置管理员密码并下线全部设备，保留二步验证。"); err == nil {
			req.Secret, err = t.password("新管理员密码")
		}
	case "reset-mfa":
		err = t.confirm("将关闭二步验证、作废恢复码并下线全部设备。")
	case "restore-port":
		err = t.confirm("将停用隐身模式并恢复启动时指定的管理端口。请先限制安全组。若只是 IP 变化，请取消并选择添加白名单。")
	case "backup":
		if len(args) > 1 {
			return errors.New("用法：leap backup [文件.gwb]")
		}
		path = "leap-" + time.Now().Format("20060102-150405") + ".gwb"
		if len(args) == 1 {
			path = args[0]
		}
		if !strings.HasSuffix(path, ".gwb") {
			return errors.New("备份文件名应以 .gwb 结尾")
		}
		req.Secret, err = t.password("独立备份密码")
	case "update":
		info, e := standalone.RunLocal(t.dir, standalone.LocalCommand{Action: "check-update"})
		if e != nil {
			return e
		}
		if info.Version == "" {
			fmt.Fprintln(t.out, info.Message)
			return nil
		}
		err = t.confirm(info.Message + "，更新会重启服务。")
		req.Version = info.Version
	default:
		return errors.New(managementHelp)
	}
	if err != nil {
		return err
	}
	result, err := standalone.RunLocal(t.dir, req)
	if err != nil {
		return err
	}
	if action == "backup" {
		if len(result.Backup) == 0 {
			return errors.New("备份内容为空")
		}
		if err = writeBackup(path, result.Backup); err != nil {
			return err
		}
		absolute, _ := filepath.Abs(path)
		fmt.Fprintln(t.out, "已保存加密备份", absolute)
	} else {
		fmt.Fprintln(t.out, result.Message)
	}
	return nil
}

func writeBackup(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := errors.Join(err, f.Close()); e != nil {
		os.Remove(path)
		return e
	}
	return nil
}

func (t *terminal) menu() error {
	actions := []struct{ title, command string }{
		{"查看服务状态", "status"}, {"查看后台地址与安全入口", "url"},
		{"查看 IP 白名单", "list-ips"}, {"添加永久 IP", "allow-ip"}, {"临时放行 IP", "temporary"}, {"移除 IP", "remove-ip"},
		{"重置管理员密码", "reset-password"}, {"重置二步验证", "reset-mfa"}, {"恢复管理端口（停用隐身）", "restore-port"},
		{"导出加密备份", "backup"}, {"检查并更新程序", "update"}, {"数据库维护", "maintenance"},
	}
	for {
		fmt.Fprintln(t.out, "\nLeap 管理工具 · "+version)
		for i, a := range actions {
			fmt.Fprintf(t.out, "%2d. %s\n", i+1, a.title)
		}
		fmt.Fprintln(t.out, " 0. 退出")
		line, err := t.read("请选择：")
		if errors.Is(err, io.EOF) || line == "0" {
			return nil
		}
		if err != nil {
			return err
		}
		i, err := strconv.Atoi(line)
		if err != nil || i < 1 || i > len(actions) {
			continue
		}
		cmd := actions[i-1].command
		var args []string
		var detected string
		switch cmd {
		case "allow-ip", "remove-ip", "temporary":
			prompt := "访问后台的公网 IP："
			if cmd != "remove-ip" {
				if addr, e := currentSSHIP(); e == nil {
					detected = addr
					prompt = "回车使用 SSH 来源 " + addr + "，或输入其他 IP："
				}
			}
			ip, e := t.read(prompt)
			if e != nil {
				return e
			}
			if ip != "" {
				args = []string{ip}
			} else if detected == "" {
				fmt.Fprintln(t.out, "请填写 IP 地址")
				continue
			}
			if cmd == "temporary" {
				duration, e := t.read("放行时长（默认 30m）：")
				if e != nil {
					return e
				}
				if duration == "" {
					duration = "30m"
				}
				args = append(args, "--ttl", duration)
				cmd = "allow-ip"
			}
		case "maintenance":
			choice, e := t.read("1. 完整性检查  2. 本机快照  3. 离线压缩说明  0. 返回：")
			if e != nil {
				return e
			}
			switch choice {
			case "1":
				cmd = "db-check"
			case "2":
				cmd = "db-snapshot"
			case "3":
				fmt.Fprintf(t.out, "请先备份并停止服务，再执行 leap --data-dir %q --compact，完成后启动服务。\n", t.dir)
				continue
			default:
				continue
			}
		}
		if err := t.runWithSSH(cmd, args, detected); err != nil {
			fmt.Fprintln(t.out, err)
		}
	}
}
