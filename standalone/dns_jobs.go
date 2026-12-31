package standalone

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Callers hold mu. No network wait may block login, log reads or heartbeat.
// configMu protects configuration across these gaps. DNS requests only pass
// immutable account, zone and record values across the lock boundary.
func outside[T any](s *Server, run func() (T, error)) (T, error) {
	s.mu.Unlock()
	defer s.mu.Lock()
	return run()
}

type dnsScheduler struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	slots  chan struct{}
	zones  singleflight.Group
	batch  *batchProgress
	busy   map[string]bool // guarded by Server.mu
}

type managedDNS struct {
	owner  *Server
	client DNS
	key    string
}

func (s *Server) dns(a Account) DNS {
	return &managedDNS{s, s.factory(a), a.ID + ":" + digest(a.Provider+"|"+a.Secret)}
}

func networkCall[T any](ctx context.Context, d *managedDNS, fn func() (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	return outside(d.owner, func() (T, error) {
		slots := d.owner.dnsJobs.slots
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			return fn()
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	})
}

func (d *managedDNS) Zones(ctx context.Context) ([]Zone, error) {
	return networkCall(ctx, d, func() ([]Zone, error) {
		v, err, _ := d.owner.dnsJobs.zones.Do(d.key, func() (any, error) { return d.client.Zones(ctx) })
		if err != nil {
			return nil, err
		}
		return v.([]Zone), nil
	})
}

func (d *managedDNS) Records(ctx context.Context, z Zone) ([]record, error) {
	return networkCall(ctx, d, func() ([]record, error) { return d.client.Records(ctx, z) })
}

func (d *managedDNS) Put(ctx context.Context, z Zone, r record) (record, error) {
	return networkCall(ctx, d, func() (record, error) { return d.client.Put(ctx, z, r) })
}

func (d *managedDNS) Delete(ctx context.Context, z Zone, r record) error {
	_, err := networkCall(ctx, d, func() (struct{}, error) { return struct{}{}, d.client.Delete(ctx, z, r) })
	return err
}

func (s *Server) startDNS() {
	j := &s.dnsJobs
	j.ctx, j.cancel = context.WithCancel(context.Background())
	j.slots = make(chan struct{}, 4)
	j.busy = make(map[string]bool)
	j.wg.Add(1)
	go func() {
		defer j.wg.Done()
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-j.ctx.Done():
				return
			case now := <-tick.C:
				s.retryDue(now)
			}
		}
	}()
}

func (s *Server) retryDue(now time.Time) {
	j := &s.dnsJobs
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, site := range s.store.state.Sites {
		if len(j.busy) >= cap(j.slots) {
			break
		}
		if j.busy[site.ID] || !site.Enabled || site.RetryAt <= 0 || site.RetryAt > now.Unix() {
			continue
		}
		j.busy[site.ID] = true
		j.wg.Add(1)
		go func() {
			defer j.wg.Done()
			s.configMu.RLock()
			defer s.configMu.RUnlock()
			s.mu.Lock()
			defer s.mu.Unlock()
			defer delete(j.busy, site.ID)
			if j.ctx.Err() != nil {
				return
			}
			for _, v := range s.store.state.Sites {
				if v.ID == site.ID && v.Enabled && v.RetryAt == site.RetryAt && v.Domain == site.Domain {
					s.retryDNS(j.ctx, v)
					return
				}
			}
		}()
	}
}

// Only an explicitly requested sync can schedule retries. Never automatically
// change a conflicting record, retry deletion, or repoint a restored site.
func (s *Server) retryDNS(parent context.Context, site Site) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	a, err := s.account(site.AccountID)
	if err == nil {
		p := s.dns(a)
		zones, e := p.Zones(ctx)
		if e != nil {
			site.deferDNS(time.Now())
			site.Message = "重新读取 DNS 账号失败"
			site.DNSStatus = "error"
			err = s.updateSite(site)
		} else if z, e := hostedZone(zones, site.Zone.ID, site.Domain); e != nil || z.Name != site.Zone.Name {
			err = errors.New("托管域名已变更")
		} else {
			site = s.syncSite(ctx, site.ID, p, true)
		}
	}
	if err != nil {
		site.RetryAt = 0
		site.DNSStatus = "error"
		site.Message = "无法安全重试，请核对 DNS 账号和托管域名"
		if s.updateSite(site) != nil {
			s.logs.service.add(logEntry{Level: "error", Logger: "dns", Message: "无法更新重试状态"})
		}
	}
	result := "失败"
	if site.DNSStatus == "ready" {
		result = "成功"
	}
	s.audit(auditEntry{Actor: "系统", Action: "重试 DNS 同步", Object: site.Domain, Result: result})
}

func (site *Site) deferDNS(now time.Time) {
	site.RetryAt = 0
	delays := [...]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}
	if site.RetryCount >= 0 && site.RetryCount < len(delays) {
		site.RetryAt = now.Add(delays[site.RetryCount]).Unix()
		site.RetryCount++
	}
}

// The UI can leave the page after submission. Keep one bounded batch per
// installation and revalidate each queued item's authority before writing.
type batchProgress struct {
	ID       string   `json:"id"`
	Total    int      `json:"total"`
	Done     int      `json:"done"`
	Domain   string   `json:"domain"`
	Failures []string `json:"failures"`
}

func (s *Server) startBatch(selected map[string]bool) (*batchProgress, error) {
	j := &s.dnsJobs
	if j.batch != nil && j.batch.Done < j.batch.Total {
		return nil, errors.New("已有一批站点正在同步")
	}
	v := s.store.state
	if _, err := validateSettings(v.Settings); err != nil {
		return nil, err
	}
	items := make(chan Site, len(selected))
	p := &batchProgress{ID: randomID(12), Total: len(selected)}
	for _, site := range v.Sites {
		if selected[site.ID] {
			if !site.Enabled {
				return nil, errors.New("请选择启用的站点")
			}
			if p.Domain == "" {
				p.Domain = site.Domain
			}
			if j.busy[site.ID] {
				return nil, errors.New("所选站点正在同步，请稍后重试")
			}
			items <- site
		}
	}
	close(items)
	if len(items) != p.Total || p.Total == 0 {
		return nil, errors.New("所选站点已变化，请刷新后重试")
	}
	j.batch = p
	for range min(cap(j.slots), p.Total) {
		j.wg.Go(func() {
			for site := range items {
				if j.ctx.Err() != nil {
					return
				}
				s.batchItem(p, v, site)
			}
		})
	}
	return p, nil
}
func (s *Server) batchItem(p *batchProgress, original state, requested Site) {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dnsJobs.ctx.Err() != nil {
		return
	}
	p.Domain = requested.Domain
	result := "站点、账号或服务器地址已变更，请核对后重试"
	v := s.store.state
	if v.Settings == original.Settings && sameAccount(original, v, requested.AccountID) {
		for _, site := range v.Sites {
			if site.ID != requested.ID || site.Domain != requested.Domain || site.Zone != requested.Zone || site.AccountID != requested.AccountID || site.CreatedAt != requested.CreatedAt {
				continue
			}
			row, _, err := s.syncNow(s.dnsJobs.ctx, site)
			if err != nil {
				result = err.Error()
			} else if row.DNSStatus != "ready" {
				result = row.Message
			} else {
				result = ""
			}
			break
		}
	}
	p.Done++
	status := "成功"
	if result != "" {
		status = "失败"
		p.Failures = append(p.Failures, requested.Domain+"　"+result)
	}
	s.audit(auditEntry{Actor: "系统", Action: "批量同步解析", Object: requested.Domain, Result: status})
}

func sameAccount(before, now state, id string) bool {
	for _, a := range before.Accounts {
		if a.ID == id {
			for _, b := range now.Accounts {
				if a == b {
					return true
				}
			}
		}
	}
	return false
}
