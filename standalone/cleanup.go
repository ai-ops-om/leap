package standalone

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// A binding is recorded from a provider response, never accepted from the site form.
type dnsBinding struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

func (p *provider) Delete(ctx context.Context, z Zone, r record) error {
	if z.ID == "" || r.ID == "" || (r.Type != "A" && r.Type != "AAAA") {
		return errors.New("无法确认解析记录身份")
	}
	switch p.kind {
	case "cloudflare":
		var result struct{ ID string }
		if err := p.cf(ctx, "DELETE", "/zones/"+url.PathEscape(z.ID)+"/dns_records/"+url.PathEscape(r.ID), nil, &result); err != nil {
			return err
		}
		if result.ID != r.ID {
			return errors.New("Cloudflare 未确认删除指定记录")
		}
		return nil
	case "dnspod":
		return p.pod(ctx, "Record.Remove", url.Values{"domain_id": {z.ID}, "record_id": {r.ID}}, &struct{}{})
	}
	return errors.New("不支持此域名服务商")
}

func (s *Site) track(r record) {
	s.Managed = slices.DeleteFunc(s.Managed, func(b dnsBinding) bool { return b.Type == r.Type })
	s.Managed = append(s.Managed, dnsBinding{r.ID, r.Type, r.Value})
}

func nameMatches(r record, domain string) bool {
	return strings.EqualFold(strings.TrimSuffix(r.Name, "."), domain)
}

func plainAddress(r record) bool {
	return r.ID != "" && !r.Proxied && !r.Disabled && (r.Line == "" || r.Line == "0") && (r.Type == "A" || r.Type == "AAAA")
}

func sameAddress(a, b string) bool {
	x, err := netip.ParseAddr(a)
	if err != nil {
		return false
	}
	y, err := netip.ParseAddr(b)
	return err == nil && x == y
}

func (s *Server) deletionRecords(ctx context.Context, site Site) (DNS, []record, error) {
	a, err := s.account(site.AccountID)
	if err != nil {
		return nil, nil, err
	}
	client := s.dns(a)
	zones, err := client.Zones(ctx)
	if err != nil {
		return nil, nil, err
	}
	zone, err := hostedZone(zones, site.Zone.ID, site.Domain)
	if err != nil || zone.Name != site.Zone.Name {
		return nil, nil, errors.New("DNS 账号或托管域名已变化，无法安全删除")
	}
	rows, err := client.Records(ctx, zone)
	return client, rows, err
}

func (s *Server) removeDNS(ctx context.Context, site Site, confirmed []dnsBinding) error {
	if len(site.Managed) == 0 && site.SyncedAt == "" && site.DNSStatus != "error" {
		return nil
	}
	client, rows, err := s.deletionRecords(ctx, site)
	if err != nil {
		return err
	}
	if len(site.Managed) == 0 {
		observed, err := s.legacyRecords(rows, site.Domain)
		if err != nil {
			return err
		}
		if !slices.Equal(confirmed, observed) {
			return errors.New("请重新打开删除窗口，核对旧版站点的解析记录")
		}
		site.Managed = observed
	}
	return deleteVerified(ctx, client, site.Zone, site.Domain, site.Managed, rows)
}

// Validate the whole set before the first deletion. A retry skips absent IDs,
// and refuses to follow a replacement record even if its IP happens to match.
func deleteVerified(ctx context.Context, client DNS, zone Zone, domain string, bindings []dnsBinding, rows []record) error {
	if len(bindings) == 0 {
		return nil
	}
	plan := []record{}
	for _, b := range bindings {
		if b.ID == "" || b.Type != "A" && b.Type != "AAAA" {
			return errors.New("缺少有效的解析记录 ID")
		}
		for _, r := range rows {
			if r.ID == b.ID {
				if !nameMatches(r, domain) || r.Type != b.Type || !sameAddress(r.Value, b.Value) || !plainAddress(r) {
					return errors.New("解析已在服务商处变更，已停止删除，请先核对记录")
				}
				plan = append(plan, r)
			} else if nameMatches(r, domain) && r.Type == b.Type {
				return errors.New("存在同名的其他解析记录，已停止删除，请先核对记录")
			}
		}
	}
	for _, r := range plan {
		if err := client.Delete(ctx, zone, r); err != nil {
			return fmt.Errorf("删除 %s 记录未确认，请重试：%w", r.Type, err)
		}
	}
	if len(plan) == 0 {
		return nil
	}
	after, err := client.Records(ctx, zone)
	if err != nil {
		return fmt.Errorf("删除后无法核对结果，请重试：%w", err)
	}
	for _, r := range after {
		for _, b := range bindings {
			if r.ID == b.ID || nameMatches(r, domain) && r.Type == b.Type {
				return errors.New("服务商仍有同名解析，稍后重试")
			}
		}
	}
	return nil
}

func (s *Server) deleteSites(ctx context.Context, selected map[string]bool, confirmed map[string][]dnsBinding) error {
	next := copyState(s.store.state)
	next.Sites = slices.DeleteFunc(next.Sites, func(v Site) bool { return selected[v.ID] })
	if err := validateReferences(next); err != nil {
		return err
	}
	if len(s.store.state.Sites)-len(next.Sites) != len(selected) {
		return errors.New("所选站点已变化，请刷新后重试")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for _, site := range s.store.state.Sites {
		if !selected[site.ID] {
			continue
		}
		if site.RetryAt != 0 {
			site.RetryAt = 0
			if err := s.updateSite(site); err != nil {
				return err
			}
		}
		if err := s.removeDNS(ctx, site, confirmed[site.ID]); err != nil {
			s.audit(auditEntry{Actor: "admin", Action: "清理站点解析", Object: site.Domain, Result: "失败"})
			return fmt.Errorf("%s：%w。已保留本地站点，部分 DNS 可能已删除，重试会先核对现有记录", site.Domain, err)
		}
		s.audit(auditEntry{Actor: "admin", Action: "核对并清理站点解析", Object: site.Domain, Result: "完成"})
	}
	return s.commit(next)
}

// For sites removed by older versions, require an exact hostname and a second
// explicit confirmation of the observed IDs. Never sweep an entire zone.
func (s *Server) legacyCleanup(w http.ResponseWriter, r *http.Request, a Account) {
	var in struct {
		credentials
		Domain  string       `json:"domain"`
		Records []dnsBinding `json:"records"`
		ZoneID  string       `json:"zone_id"`
	}
	if err := decode(w, r, &in); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name, err := normalizeDomain(in.Domain)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if len(in.Records) > 0 && !s.confirmMutation(w, r, in.credentials, "清理遗留解析 "+name) {
		return
	}
	if name == s.adminDomain() || slices.ContainsFunc(s.store.state.Sites, func(v Site) bool { return v.Domain == name }) {
		writeError(w, 409, "该域名仍在使用，请先到站点管理核对")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	client := s.dns(a)
	zones, err := client.Zones(ctx)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	var zone Zone
	for _, z := range zones {
		if (name == z.Name || strings.HasSuffix(name, "."+z.Name)) && len(z.Name) > len(zone.Name) {
			zone = z
		}
	}
	if zone.ID == "" {
		writeError(w, 400, "此账号未托管该域名")
		return
	}
	rows, err := client.Records(ctx, zone)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	matches, err := s.legacyRecords(rows, name)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if len(in.Records) == 0 {
		writeJSON(w, 200, map[string]any{"domain": name, "zone_id": zone.ID, "records": matches})
		return
	}
	if in.ZoneID != zone.ID || !slices.Equal(in.Records, matches) {
		writeError(w, 409, "解析已经变化，请重新查询")
		return
	}
	if err = deleteVerified(ctx, client, zone, name, matches, rows); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"deleted": true})
}

func (s *Server) legacyRecords(rows []record, name string) ([]dnsBinding, error) {
	matches := []dnsBinding{}
	for _, r := range rows {
		if !nameMatches(r, name) || r.Type != "A" && r.Type != "AAAA" {
			continue
		}
		addr := s.store.state.Settings.IPv4
		if r.Type == "AAAA" {
			addr = s.store.state.Settings.IPv6
		}
		if !plainAddress(r) || !sameAddress(addr, r.Value) || slices.ContainsFunc(matches, func(m dnsBinding) bool { return m.Type == r.Type }) {
			return nil, errors.New("发现多条、分线路或不指向本机的解析，请到服务商处核对")
		}
		matches = append(matches, dnsBinding{r.ID, r.Type, r.Value})
	}
	return matches, nil
}
