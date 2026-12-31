package gateway

import (
	"net"
	"net/http"
	"sync/atomic"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// TCPGauge counts open incoming TCP connections, including idle keep-alives.
// StateActive can occur many times per connection, especially with HTTP/2.
type TCPGauge struct{ open atomic.Int64 }

func (g *TCPGauge) Observe(_ net.Conn, state http.ConnState) {
	switch state {
	case http.StateNew:
		g.open.Add(1)
	case http.StateClosed, http.StateHijacked:
		g.open.Add(-1)
	}
}

func (g *TCPGauge) Count() int64 { return g.open.Load() }

// A Caddy server can contain multiple gateway handlers, including health routes.
// Install one callback per server during provisioning, before it starts accepting.
func (a *App) trackConnections(server *caddyhttp.Server) {
	if _, loaded := a.trackedServers.LoadOrStore(server, struct{}{}); !loaded {
		server.RegisterConnState(a.connections.Observe)
	}
}

func (a *App) TCPConnections() int64 { return a.connections.Count() }
