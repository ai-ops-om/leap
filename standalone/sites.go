package standalone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

type Fallback struct {
	URLs   []string `json:"urls,omitempty"`
	Source string   `json:"source,omitempty"`
}

type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (site Site) destinations() []string {
	if site.Targets != nil {
		return site.Targets
	}
	if site.Target != "" {
		return []string{site.Target}
	}
	return []string{}
}

func normalizeURLs(values []string, domain string) ([]string, error) {
	result := []string{}
	seen := map[string]bool{}
	for _, raw := range values {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if !strings.Contains(v, "://") {
			v = "https://" + v
		}
		target, err := normalizeTarget(v, domain)
		if err != nil {
			return nil, err
		}
		if !seen[target] {
			seen[target] = true
			result = append(result, target)
		}
	}
	return result, nil
}

func (site *Site) normalize() error {
	targets, err := normalizeURLs(site.destinations(), site.Domain)
	if err != nil {
		return err
	}
	site.Target = ""
	site.Targets = targets
	if b, _ := json.Marshal(targets); len(b) > 64<<10 {
		return errors.New("跳转地址合计过长，请拆分站点")
	}
	if len(site.Fallback.URLs) > 8 {
		return errors.New("最多设置 8 个兜底地址")
	}
	site.Fallback.URLs, err = normalizeURLs(site.Fallback.URLs, site.Domain)
	if err != nil {
		return err
	}
	if site.Fallback.Source != "" {
		site.Fallback.Source, err = normalizeDomain(site.Fallback.Source)
		if err != nil {
			return err
		}
	}
	if b, _ := json.Marshal(site.Fallback); len(b) > 16<<10 {
		return errors.New("兜底地址合计过长")
	}
	return nil
}

func validateReferences(value state) error {
	groups := map[string]bool{"": true}
	for _, g := range value.Groups {
		if groups[g.ID] || g.Name == "" {
			return errors.New("站点分组数据无效")
		}
		groups[g.ID] = true
	}
	links := map[string]string{}
	for _, v := range value.Sites {
		if !groups[v.GroupID] {
			return errors.New("请选择已有分组")
		}
		links[v.Domain] = v.Fallback.Source
	}
	for domain := range links {
		seen := map[string]bool{}
		for name := domain; name != ""; name = links[name] {
			if _, exists := links[name]; !exists {
				return fmt.Errorf("找不到兜底站点 %s", name)
			}
			if seen[name] || len(seen) > 32 {
				return errors.New("兜底站点不能循环引用，且最多关联 32 层")
			}
			seen[name] = true
		}
	}
	return nil
}

// Match a fresh provider-owned zone, not the name supplied by the browser.
// More-specific delegated zones take precedence over parent zones.
func hostedZone(zones []Zone, id, domain string) (Zone, error) {
	var match Zone
	for _, z := range zones {
		name, e := normalizeDomain(z.Name)
		if e != nil || z.ID == "" {
			continue
		}
		if (domain == name || strings.HasSuffix(domain, "."+name)) && len(name) > len(match.Name) {
			match = Zone{ID: z.ID, Name: name}
		}
	}
	if id == "" || match.ID != id {
		return Zone{}, errors.New("请选择当前 DNS 账号已托管的主域名")
	}
	if domain != match.Name && strings.Contains(strings.TrimSuffix(domain, "."+match.Name), ".") {
		return Zone{}, errors.New("仅允许主域名或一个子域名前缀，例如 go")
	}
	return match, nil
}

func (s *Server) saveSite(w http.ResponseWriter, r *http.Request, id string) {
	var input struct {
		credentials
		Domain    string   `json:"domain"`
		Target    string   `json:"target"`
		Targets   []string `json:"targets"`
		Fallback  Fallback `json:"fallback"`
		AccountID string   `json:"account_id"`
		Zone      Zone     `json:"zone"`
		GroupID   string   `json:"group_id"`
		Enabled   bool     `json:"enabled"`

		Code int `json:"code"` // Older consoles submitted this field. It never changes gateway behavior.
	}
	if err := decode(w, r, &input); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	domain, err := normalizeDomain(input.Domain)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if domain == s.adminDomain() {
		writeError(w, 400, "此域名是管理后台地址，请使用其他入口域名")
		return
	}
	if !s.confirmMutation(w, r, input.credentials, "保存站点 "+domain) {
		return
	}
	next := s.store.state
	next.Sites = slices.Clone(next.Sites)
	site := Site{ID: id, Domain: domain, Target: input.Target, Targets: input.Targets, Fallback: input.Fallback, AccountID: input.AccountID, Zone: input.Zone, GroupID: input.GroupID, Enabled: input.Enabled, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	if err = site.normalize(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	index := slices.IndexFunc(next.Sites, func(v Site) bool { return v.Domain == domain })
	if id != "" && (index < 0 || next.Sites[index].ID != id) {
		writeError(w, 409, "站点不存在或已变更，请刷新后重试")
		return
	}
	if input.AccountID == "" || input.Zone.ID == "" {
		writeError(w, 400, "请先选择 DNS 账号和已托管的主域名")
		return
	}
	if index >= 0 && (next.Sites[index].AccountID != input.AccountID || next.Sites[index].Zone.ID != input.Zone.ID) {
		writeError(w, 409, "已有站点绑定了其他 DNS 账号或主域名，请核对后再操作")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	a, e := s.account(input.AccountID)
	if e != nil {
		writeError(w, 400, e.Error())
		return
	}
	provider := s.dns(a)
	zones, e := provider.Zones(ctx)
	if e != nil {
		writeError(w, 502, e.Error())
		return
	}
	zone, e := hostedZone(zones, input.Zone.ID, domain)
	if e != nil {
		writeError(w, 400, e.Error())
		return
	}
	site.Zone = zone
	auditObject(w, site.Domain, 0)
	if index >= 0 && id == "" {
		// Creating the same domain appends unique destinations without touching DNS.
		old := next.Sites[index]
		old.Targets = append(slices.Clone(old.destinations()), site.Targets...)
		if err = old.normalize(); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		next.Sites[index] = old
		if err = s.commitSite(next, index); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, old)
		return
	}
	var previous Site
	if index < 0 {
		if len(next.Sites) >= 1000 {
			writeError(w, 400, "单机最多管理 1000 个站点")
			return
		}
		site.ID = randomID(12)
		index = len(next.Sites)
		next.Sites = append(next.Sites, site)
	} else {
		previous = next.Sites[index]
		site.CreatedAt = previous.CreatedAt
		site.Managed = previous.Managed
		site.SyncedAt = previous.SyncedAt
	}
	next.Sites[index] = site
	if err = validateReferences(next); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	syncDNS := site.Enabled && (previous.ID == "" || !previous.Enabled || previous.DNSStatus != "ready")
	if syncDNS {
		if _, err = validateSettings(next.Settings); err != nil {
			writeError(w, 400, "请先在服务器设置中确认服务器公网 IP")
			return
		}
		site.DNSStatus = "pending"
		site.Message = "等待更新解析"
	} else {
		site.DNSStatus = previous.DNSStatus
		site.Message = previous.Message
	}
	if !site.Enabled {
		site.Message = "站点已停用，原 DNS 解析保留"
	}
	next.Sites[index] = site
	if err = s.commitSite(next, index); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if syncDNS {
		site = s.syncSite(ctx, site.ID, provider, false)
	}
	writeJSON(w, 200, site)
}

func (s *Server) groupAPI(w http.ResponseWriter, r *http.Request) {
	var in struct{ Action, ID, Name string }
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	next := copyState(s.store.state)
	i := slices.IndexFunc(next.Groups, func(g Group) bool { return g.ID == in.ID })
	if in.Action == "delete" && i >= 0 {
		auditObject(w, "删除分组 · "+next.Groups[i].Name, 0)
		next.Groups = slices.Delete(next.Groups, i, i+1)
		for j := range next.Sites {
			if next.Sites[j].GroupID == in.ID {
				next.Sites[j].GroupID = ""
			}
		}
	} else if in.Action == "save" && (in.ID == "" || i >= 0) {
		if in.Name == "" || len([]rune(in.Name)) > 50 || slices.ContainsFunc(next.Groups, func(g Group) bool { return g.ID != in.ID && strings.EqualFold(g.Name, in.Name) }) {
			writeError(w, 400, "请输入不重复的分组名称，最多 50 个字")
			return
		}
		auditObject(w, "保存分组 · "+in.Name, 0)
		if i < 0 {
			next.Groups = append(next.Groups, Group{randomID(12), in.Name})
		} else {
			next.Groups[i].Name = in.Name
		}
	} else {
		writeError(w, 400, "分组不存在或操作无效")
		return
	}
	if err := s.store.save(next); err != nil {
		writeError(w, 500, "分组保存失败")
		return
	}
	writeJSON(w, 200, next.Groups)
}

func (s *Server) batchAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		credentials
		Action    string                  `json:"action"`
		IDs       []string                `json:"ids"`
		Targets   []string                `json:"targets"`
		Mode      string                  `json:"mode"`
		Revision  string                  `json:"revision"`
		Confirmed map[string][]dnsBinding `json:"confirmed"`
		GroupID   string                  `json:"group_id"`
	}
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 1000 {
		writeError(w, 400, "请先选择站点")
		return
	}
	if in.Action == "delete" || in.Action == "sync" {
		label := "批量同步域名解析"
		if in.Action == "delete" {
			label = "删除站点并清理解析"
		}
		if !s.confirmMutation(w, r, in.credentials, fmt.Sprintf("%s（%d 个站点）", label, len(in.IDs))) {
			return
		}
	}
	next := copyState(s.store.state)
	selected := map[string]bool{}
	for _, id := range in.IDs {
		selected[id] = true
	}
	var hosts []string
	for i, v := range next.Sites {
		if selected[v.ID] {
			hosts = append(hosts, v.Domain)
			if in.Action == "move" {
				next.Sites[i].GroupID = in.GroupID
			}

		}
	}
	if len(hosts) != len(in.IDs) {
		writeError(w, 409, "所选站点已变化，请刷新后重试")
		return
	}
	switch in.Action {
	case "targets":
		if in.Revision != s.stateRevision(r) {
			writeError(w, 409, "站点配置已变更，请刷新后重新选择")
			return
		}
		if in.Mode != "replace" && in.Mode != "append" {
			writeError(w, 400, "请选择替换或追加")
			return
		}
		for i := range next.Sites {
			site := &next.Sites[i]
			if !selected[site.ID] {
				continue
			}
			targets, err := normalizeURLs(in.Targets, site.Domain)
			if err != nil || len(targets) == 0 {
				writeError(w, 400, site.Domain+" 的跳转目标无效，请检查网址或循环跳转")
				return
			}
			if in.Mode == "append" {
				targets = append(site.destinations(), targets...)
			}
			site.Targets = targets
			if err := site.normalize(); err != nil {
				writeError(w, 400, err.Error())
				return
			}
		}
		if !s.confirmMutation(w, r, in.credentials, fmt.Sprintf("批量修改 %d 个站点的跳转目标", len(hosts))) {
			return
		}
		auditObject(w, "批量修改跳转目标", len(hosts))
	case "sync":
		auditObject(w, "同步站点解析", len(in.IDs))
		progress, err := s.startBatch(selected)
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 202, progress)
		return
	case "preview-delete":
		auditObject(w, "核对删除范围", len(in.IDs))
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		observed := map[string][]dnsBinding{}
		for _, site := range next.Sites {
			if !selected[site.ID] || len(site.Managed) > 0 || site.SyncedAt == "" && site.DNSStatus != "error" {
				continue
			}
			_, records, err := s.deletionRecords(ctx, site)
			if err != nil {
				writeError(w, 409, err.Error())
				return
			}
			matches, err := s.legacyRecords(records, site.Domain)
			if err != nil {
				writeError(w, 409, err.Error())
				return
			}
			observed[site.ID] = matches
		}
		writeJSON(w, 200, observed)
		return
	case "delete":
		auditObject(w, "删除站点", len(in.IDs))
		if err := s.deleteSites(r.Context(), selected, in.Confirmed); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]int{"count": len(hosts)})
		return
	case "move":
		auditObject(w, "移动分组", len(in.IDs))
	default:
		writeError(w, 400, "不支持此操作")
		return
	}
	if err := validateReferences(next); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if err := s.commit(next); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]int{"count": len(hosts)})
}
