package standalone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func (s *Server) updateSite(site Site) error {
	next := s.store.state
	for i := range next.Sites {
		if next.Sites[i].ID == site.ID {
			next.Sites = slices.Clone(next.Sites)
			next.Sites[i] = site
			return s.commitSite(next, i)
		}
	}
	return errors.New("站点已移除")
}

func (s *Server) syncSite(ctx context.Context, id string, provider DNS, retry bool) Site {
	var site Site
	for _, v := range s.store.state.Sites {
		if v.ID == id {
			site = v
		}
	}
	site.Managed = slices.Clone(site.Managed)
	site.RetryAt = 0
	if !retry {
		site.RetryCount = 0
	}
	fail := func(err error) Site {
		site.DNSStatus = "error"
		site.Message = err.Error()
		if e := s.updateSite(site); e != nil {
			site.Message += "；" + e.Error()
		}
		return site
	}
	// Persist intent before changing external records. Retrying always lists records afresh.
	site.DNSStatus = "pending"
	site.Message = "正在更新域名解析"
	if err := s.updateSite(site); err != nil {
		return fail(err)
	}
	records, err := provider.Records(ctx, site.Zone)
	if err != nil {
		site.deferDNS(time.Now())
		return fail(err)
	}
	plan, err := planRecords(site, s.store.state.Settings, records)
	if err != nil {
		return fail(err)
	}
	if retry {
		for _, r := range plan {
			if r.ID != "" {
				return fail(errors.New("现有解析需要修改，已停止自动重试，请核对后手动同步"))
			}
		}
	}
	for _, r := range plan {
		saved, err := provider.Put(ctx, site.Zone, r)
		if err != nil {
			site.deferDNS(time.Now())
			return fail(fmt.Errorf("部分解析可能已更新：%s。可点击重试，系统会先核对已有记录", err))
		}
		if saved.ID == "" {
			return fail(errors.New("域名服务商未确认记录 ID"))
		}
		site.Managed = slices.Clone(site.Managed)
		site.track(saved)
		if err = s.updateSite(site); err != nil {
			return fail(err)
		}
	}
	// Confirm the provider's actual record state, including responses lost during a write.
	records, err = provider.Records(ctx, site.Zone)
	if err != nil {
		site.deferDNS(time.Now())
		return fail(err)
	}
	remaining, err := planRecords(site, s.store.state.Settings, records)
	if err != nil {
		return fail(err)
	}
	if len(remaining) > 0 {
		site.deferDNS(time.Now())
		return fail(errors.New("服务商尚未确认全部解析，请稍后重试"))
	}
	site.Managed = nil
	for _, row := range records {
		if nameMatches(row, site.Domain) && plainAddress(row) {
			site.track(row)
		}
	}
	site.RetryCount = 0
	site.DNSStatus = "ready"
	site.Message = "解析已同步。公网解析生效后，首次 HTTPS 访问自动申请证书。"
	site.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	if err = s.updateSite(site); err != nil {
		return fail(err)
	}
	return site
}

func (s *Server) siteAPI(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	id := parts[0]
	var site Site
	for _, v := range s.store.state.Sites {
		if v.ID == id {
			site = v
		}
	}
	if site.ID == "" {
		writeError(w, 404, "找不到此站点")
		return
	}
	if len(parts) == 2 && parts[1] == "history" && (r.Method == "GET" || r.Method == "POST") {
		s.historyAPI(w, r, site)
		return
	}
	if len(parts) == 2 && parts[1] == "sync" && r.Method == "POST" {
		if !s.confirmOnly(w, r, "同步域名解析 "+site.Domain) {
			return
		}
		result, status, err := s.syncNow(r.Context(), site)
		if err != nil {
			writeError(w, status, err.Error())
			return
		}
		writeJSON(w, status, result)
		return
	}
	if len(parts) == 2 && parts[1] == "check" && r.Method == "POST" {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		ips, err := outside(s, func() ([]netip.Addr, error) { return net.DefaultResolver.LookupNetIP(ctx, "ip", site.Domain) })
		match := false
		actual := []string{}
		for _, ip := range ips {
			v := ip.Unmap().String()
			actual = append(actual, v)
			if v == s.store.state.Settings.IPv4 || v == s.store.state.Settings.IPv6 {
				match = true
			}
		}
		writeJSON(w, 200, map[string]any{"matches": match && err == nil, "addresses": actual, "message": "DNS 缓存会分批更新，此结果来自服务器当前使用的解析器；不代表所有地区已经生效"})
		return
	}
	if len(parts) != 1 {
		writeError(w, 404, "找不到此操作")
		return
	}
	if r.Method == "PUT" {
		s.saveSite(w, r, id)
		return
	}
	if r.Method == "DELETE" {
		if !s.confirmOnly(w, r, "删除站点 "+site.Domain) {
			return
		}
		if err := s.deleteSites(r.Context(), map[string]bool{id: true}, nil); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"message": "站点已删除，关联的托管解析已清理"})
		return
	}
	writeError(w, 405, "不支持此操作")
}

func (s *Server) syncNow(parent context.Context, site Site) (Site, int, error) {
	id := site.ID
	if _, err := validateSettings(s.store.state.Settings); err != nil {
		return site, 400, errors.New("请先确认新机器的公网 IP，再同步解析")
	}
	if !site.Enabled {
		return site, 400, errors.New("请先编辑并启用站点")
	}
	if s.dnsJobs.busy[id] {
		return site, 409, errors.New("此站点正在同步")
	}
	s.dnsJobs.busy[id] = true
	defer delete(s.dnsJobs.busy, id)
	a, err := s.account(site.AccountID)
	if err != nil {
		return site, 400, err
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	provider := s.dns(a)
	zones, e := provider.Zones(ctx)
	if e != nil {
		site.RetryCount = 0
		site.deferDNS(time.Now())
		if err := s.updateSite(site); err != nil {
			return site, 500, err
		}
		return site, 502, e
	}
	zone, e := hostedZone(zones, site.Zone.ID, site.Domain)
	if e != nil || zone.Name != site.Zone.Name {
		return site, 409, errors.New("当前 DNS 账号已不再托管该入口，请核对账号和主域名")
	}
	return s.syncSite(ctx, id, provider, false), 200, nil
}
