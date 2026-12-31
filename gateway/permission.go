package gateway

import (
	"context"
	"fmt"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddytls"
)

func init() { caddy.RegisterModule(Permission{}) }

// Permission replaces the loopback /check call with an in-process lookup.
type Permission struct{ app *App }

func (Permission) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "tls.permission.gateway", New: func() caddy.Module { return new(Permission) }}
}

func (p *Permission) Provision(ctx caddy.Context) error {
	a, err := ctx.App("gateway")
	if err != nil {
		return err
	}
	p.app = a.(*App)
	return nil
}

func (p *Permission) CertificateAllowed(ctx context.Context, name string) error {
	if p.app.Local && name != "" {
		if routes := p.app.snapshot(ctx); routes != nil && name == routes.admin {
			return nil
		}
	}
	allowed, err := p.app.allowed(ctx, name)
	if err != nil {
		return fmt.Errorf("gateway certificate permission: %w", err)
	}
	if !allowed {
		return caddytls.ErrPermissionDenied
	}
	return nil
}

func (p *Permission) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	if d.NextArg() || d.NextBlock(0) {
		return d.ArgErr()
	}
	return nil
}

var (
	_ caddy.Provisioner           = (*Permission)(nil)
	_ caddyfile.Unmarshaler       = (*Permission)(nil)
	_ caddytls.OnDemandPermission = (*Permission)(nil)
)
