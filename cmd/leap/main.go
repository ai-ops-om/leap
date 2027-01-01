// leap is the single-machine owner console, gateway and DNS runtime.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/caddyserver/caddy/v2"
	caddycmd "github.com/caddyserver/caddy/v2/cmd"
	_ "github.com/caddyserver/caddy/v2/modules/standard"
	_ "github.com/mholt/caddy-ratelimit"
	_ "github.com/pberkel/caddy-tls-issuer-rate-limit"
	_ "github.com/pberkel/caddy-tls-permission-policy"

	_ "github.com/ai-ops-om/leap/gateway"
	"github.com/ai-ops-om/leap/standalone"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("leap", version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "caddy" {
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		caddycmd.Main()
		return
	}
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		if err := runManagement(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "leap:", err)
			os.Exit(1)
		}
		return
	}
	flags := flag.NewFlagSet("leap", flag.ExitOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), managementHelp)
		fmt.Fprintln(flags.Output(), "\n启动与离线维护参数")
		flags.PrintDefaults()
	}
	o := standalone.Options{Version: version}
	flags.StringVar(&o.DataDir, "data-dir", "./gateway-data", "本机数据和证书目录（备份时请使用页面导出）")
	flags.StringVar(&o.AdminListen, "listen", ":8080", "管理页面监听地址")
	flags.StringVar(&o.AdminDomain, "admin-domain", "", "可选：管理后台域名，Caddy 自动签发 HTTPS（DNS 需已指向本机）")
	flags.StringVar(&o.Email, "email", "", "可选：HTTPS 证书通知邮箱")
	flags.IntVar(&o.HTTPPort, "http-port", 80, "站点 HTTP 端口")
	flags.IntVar(&o.HTTPSPort, "https-port", 443, "站点 HTTPS 端口")
	flags.BoolVar(&o.HTTPOnly, "http-only", false, "仅限本地预览：关闭站点 HTTPS")
	showEntry := flags.Bool("show-entry", false, "离线查看本机后台安全入口路径（需先停止服务）")
	compact := flags.Bool("compact", false, "离线检查并压缩数据库，请先停止服务")
	restorePort := flags.Bool("restore-admin-port", false, "离线恢复管理端口并停用隐身模式（需先停止服务）")
	_ = flags.Parse(os.Args[1:])
	if flags.NArg() != 0 {
		flags.Usage()
		os.Exit(2)
	}
	if *restorePort {
		if err := standalone.RestoreAdminPort(o.DataDir); err != nil {
			log.Fatal(err)
		}
		fmt.Println("已恢复启动参数指定的监听地址，请确认安全组限制后启动服务")
		return
	}
	if *compact {
		if err := standalone.CompactDatabase(o.DataDir); err != nil {
			log.Fatal(err)
		}
		fmt.Println("数据库压缩与校验完成")
		return
	}
	if *showEntry {
		path, err := standalone.ShowEntry(o.DataDir)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(path)
		return
	}
	console, code, err := standalone.New(o)
	if err != nil {
		log.Fatal(err)
	}
	defer console.Close()
	listener, err := console.ListenAdmin()
	if err != nil {
		log.Fatalf("管理端口无法启动，请确认 %s 未被占用：%v", o.AdminListen, err)
	}
	if err = console.StartGateway(); err != nil {
		listener.Close()
		log.Fatalf("Caddy 启动失败，请检查站点端口：%v", err)
	}
	defer caddy.Stop()
	if stopControl, err := console.StartControl(); err != nil {
		log.Printf("本机管理接口未启动：%v", err)
	} else {
		defer stopControl()
	}
	address, domain := console.AdminEndpoints()
	if host, port, err := net.SplitHostPort(address); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		address = "服务器IP:" + port
	}
	fmt.Printf("\nleap %s 站点跳转已启动\n管理页面：http://%s\n", version, address)
	if code != "" {
		fmt.Printf("首次使用初始化码：%s\n打开页面确认服务器 IP 并设置管理员密码。\n", code)
	}
	if domain != "" {
		fmt.Printf("HTTPS 后台：https://%s（域名解析和证书就绪后可用）\n", domain)
	} else {
		fmt.Println("首次设置建议在可信网络完成。公网使用请通过 --admin-domain 启用 HTTPS 后台。")
	}
	server := &http.Server{Handler: console.Handler(), ConnState: console.AdminConnState, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	failures := make(chan error, 1)
	go func() { failures <- server.Serve(listener) }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
	case err = <-failures:
		if err != http.ErrServerClosed {
			log.Printf("管理页面已停止：%v", err)
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
}
