package standalone

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const releaseRoot = "https://github.com/ai-ops-om/leap/releases/"

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func newerRelease(tag, current string) bool {
	a, b := releaseTag.FindStringSubmatch(tag), releaseTag.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

type updateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest,omitempty"`
	Available bool   `json:"available"`
	Managed   bool   `json:"managed"`
	Platform  string `json:"platform"`
	Phase     string `json:"phase,omitempty"`
	Target    string `json:"target,omitempty"`
	Message   string `json:"message,omitempty"`
}

type updateManager struct {
	checking                         sync.Mutex
	mu                               sync.Mutex
	current, latest, dir, statusFile string
	checked                          time.Time
	transport                        http.RoundTripper
}

func newUpdateManager(version string) *updateManager {
	if version == "" {
		version = "dev"
	}
	u := &updateManager{current: version}
	if os.Getenv("LEAP_SYSTEMD_UPDATE") == "1" && runtime.GOOS == "linux" && releaseTag.MatchString(version) {
		u.dir = "/run/leap"
		u.statusFile = "/run/leap-update.status"
	}
	return u
}

// Never follow arbitrary redirects or use a download URL supplied by the browser.
func (u *updateManager) check(ctx context.Context, force bool) string {
	u.checking.Lock()
	defer u.checking.Unlock()
	u.mu.Lock()
	cached := !force && u.latest != "" && time.Since(u.checked) < 6*time.Hour
	u.mu.Unlock()
	if cached {
		return ""
	}
	client := http.Client{Transport: u.transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseRoot+"latest", nil)
	if err != nil {
		return "无法创建版本检查请求"
	}
	resp, err := client.Do(req)
	if err != nil {
		return "暂时无法连接 GitHub，请稍后重试。"
	}
	defer resp.Body.Close()
	dest, err := resp.Location()
	if err != nil || resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return "无法读取最新稳定版，请稍后重试。"
	}
	tag, ok := strings.CutPrefix(dest.String(), releaseRoot+"tag/")
	if !ok || !releaseTag.MatchString(tag) {
		return "GitHub 返回的版本格式无效。"
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.latest = tag
	u.checked = time.Now()
	return ""
}

func (u *updateManager) info() updateInfo {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := updateInfo{Current: u.current, Latest: u.latest, Available: newerRelease(u.latest, u.current), Managed: u.dir != "", Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if !out.Managed {
		return out
	}
	if files, _ := filepath.Glob(filepath.Join(u.dir, "update-v*")); len(files) > 0 {
		out.Phase = "queued"
		out.Target = strings.TrimPrefix(filepath.Base(files[0]), "update-")
	}
	if data, err := os.ReadFile(u.statusFile); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) == 2 && releaseTag.MatchString(fields[1]) {
			if out.Phase == "" || fields[1] == out.Target && (fields[0] == "downloading" || fields[0] == "restarting") {
				out.Phase, out.Target = fields[0], fields[1]
			}
		}
	}
	return out
}

// Only an empty request file may cross the service boundary. The separate
// systemd worker checks the official release again and owns the binary.
func (u *updateManager) queue(tag string, snapshot func() error) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.dir == "" {
		return errors.New("当前安装方式不支持在线更新")
	}
	if tag != u.latest || !newerRelease(tag, u.current) || time.Since(u.checked) > 6*time.Hour {
		return errors.New("请先重新检查可用版本")
	}
	pending, err := filepath.Glob(filepath.Join(u.dir, "update-v*"))
	if err != nil || len(pending) != 0 {
		return errors.New("已有更新任务正在执行")
	}
	if err := snapshot(); err != nil {
		return errors.New("无法保存升级前数据库快照，请检查数据目录与可用空间")
	}
	f, err := os.OpenFile(filepath.Join(u.dir, "update-"+tag), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("无法提交更新，请重新运行一键安装脚本")
	}
	return f.Close()
}
