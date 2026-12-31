package standalone

import (
	"errors"
	"net"
	"sync"
)

// Keep the HTTP server and its in-flight HTTPS proxy connection alive across a
// change of bind address. Accept retries only when a listener was replaced.
type adminListener struct {
	mu         sync.Mutex
	current    net.Listener
	configured string
}

func adminBind(address string, local bool) string {
	if !local {
		return address
	}
	_, port, _ := net.SplitHostPort(address)
	return net.JoinHostPort("127.0.0.1", port)
}

func (s *Server) ListenAdmin() (net.Listener, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return nil, errors.New("管理端口已启动")
	}
	addr := s.options.AdminListen
	ln, err := net.Listen("tcp", adminBind(addr, s.store.state.AdminHTTPS.LocalOnly))
	if err != nil {
		return nil, err
	}
	s.listener = &adminListener{current: ln, configured: addr}
	return s.listener, nil
}

func (l *adminListener) Accept() (net.Conn, error) {
	for {
		l.mu.Lock()
		ln := l.current
		l.mu.Unlock()
		if ln == nil {
			return nil, net.ErrClosed
		}
		conn, err := ln.Accept()
		l.mu.Lock()
		changed := l.current != ln
		l.mu.Unlock()
		if !changed {
			return conn, err
		}
		if conn != nil {
			conn.Close()
		}
	}
}
func (l *adminListener) Addr() net.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current == nil {
		return nil
	}
	return l.current.Addr()
}
func (l *adminListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current == nil {
		return nil
	}
	err := l.current.Close()
	l.current = nil
	return err
}

func (l *adminListener) switchBind(local bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current == nil {
		return net.ErrClosed
	}
	target, previous := adminBind(l.configured, local), adminBind(l.configured, !local)
	if target == previous {
		return nil
	}
	if err := l.current.Close(); err != nil {
		return err
	}
	var err error
	l.current, err = net.Listen("tcp", target)
	if err != nil {
		var rollback error
		l.current, rollback = net.Listen("tcp", previous)
		return errors.Join(err, rollback)
	}
	return nil
}

// Only report the actual bound address. Never advertise a public HTTP login
// after direct access was disabled, including on restart.
func (s *Server) AdminEndpoints() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return adminBind(s.options.AdminListen, s.store.state.AdminHTTPS.LocalOnly), s.adminDomain()
}
