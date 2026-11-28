package machine

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/komari-monitor/komari/internal/pki"
)

type connectionKey struct{}
type identityKey struct{}
type IdentityContext struct {
	service  *Service
	identity pki.VerifiedIdentity
	chain    []byte
}

func (c *IdentityContext) NodeUUID() string     { return c.identity.NodeUUID }
func (c *IdentityContext) SerialNumber() string { return c.identity.SerialNumber }
func (c *IdentityContext) Fingerprint() string  { return c.identity.CertFingerprint }
func (c *IdentityContext) NotAfter() time.Time  { return c.identity.NotAfter }
func (c *IdentityContext) ChainPEM() []byte     { return append([]byte(nil), c.chain...) }
func FromContext(ctx context.Context) *IdentityContext {
	value, _ := ctx.Value(identityKey{}).(*IdentityContext)
	return value
}
func (c *IdentityContext) Revalidate(ctx context.Context) error {
	_, err := c.service.Verify(ctx, c.chain, false, time.Now().UTC())
	return err
}

type connectionBinding struct {
	node, serial, method string
	chain                []byte
	deadline             *time.Timer
}
type managedConn struct {
	net.Conn
	runtime *connectionRuntime
	once    sync.Once
}

func (c *managedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.runtime.remove(c) })
	return err
}

type trackedListener struct {
	net.Listener
	runtime *connectionRuntime
}

func (l *trackedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tracked := &managedConn{Conn: conn, runtime: l.runtime}
	l.runtime.mu.Lock()
	if l.runtime.closed {
		l.runtime.mu.Unlock()
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	l.runtime.connections[tracked] = nil
	l.runtime.mu.Unlock()
	return tracked, nil
}

type connectionRuntime struct {
	service     *Service
	mu          sync.Mutex
	connections map[*managedConn]*connectionBinding
	control     map[string][]byte
	cancel      context.CancelFunc
	done        chan struct{}
	closeOnce   sync.Once
	closed      bool
}

func newConnectionRuntime(s *Service) *connectionRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	runtime := &connectionRuntime{service: s, connections: map[*managedConn]*connectionBinding{}, control: map[string][]byte{}, cancel: cancel, done: make(chan struct{})}
	go runtime.watch(ctx)
	return runtime
}
func (r *connectionRuntime) remove(conn *managedConn) {
	r.mu.Lock()
	if binding := r.connections[conn]; binding != nil && binding.deadline != nil {
		binding.deadline.Stop()
	}
	delete(r.connections, conn)
	r.mu.Unlock()
}
func (r *connectionRuntime) close() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		r.cancel()
		<-r.done
		r.mu.Lock()
		var conns []*managedConn
		for conn := range r.connections {
			conns = append(conns, conn)
		}
		r.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
}
func (s *Service) TrackListener(listener net.Listener) net.Listener {
	return &trackedListener{Listener: listener, runtime: s.runtime}
}
func (s *Service) ConnContext(ctx context.Context, conn net.Conn) context.Context {
	if tlsConn, ok := conn.(*tls.Conn); ok {
		conn = tlsConn.NetConn()
	}
	if tracked, ok := conn.(*managedConn); ok && tracked.runtime == s.runtime {
		return context.WithValue(ctx, connectionKey{}, tracked)
	}
	return ctx
}
func (s *Service) AuthenticateRequest(r *http.Request, allowPending bool) (context.Context, error) {
	conn, ok := r.Context().Value(connectionKey{}).(*managedConn)
	if !ok || conn.runtime != s.runtime || r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return nil, ErrDenied
	}
	var chain []byte
	for _, cert := range r.TLS.PeerCertificates {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})...)
	}
	identity, err := s.Verify(r.Context(), chain, allowPending, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	s.runtime.mu.Lock()
	old := s.runtime.connections[conn]
	if old != nil && (old.node != identity.NodeUUID || old.serial != identity.SerialNumber || old.method != "mtls") {
		s.runtime.mu.Unlock()
		return nil, ErrDenied
	}
	if old == nil {
		binding := &connectionBinding{node: identity.NodeUUID, serial: identity.SerialNumber, method: "mtls", chain: chain}
		binding.deadline = time.AfterFunc(time.Until(identity.NotAfter), func() { _ = conn.Close() })
		s.runtime.connections[conn] = binding
	}
	s.runtime.mu.Unlock()
	return context.WithValue(r.Context(), identityKey{}, &IdentityContext{service: s, identity: *identity, chain: chain}), nil
}
func (s *Service) BindLegacyRequest(r *http.Request, node string) error {
	if !s.AllowLegacy(r.Context(), node) {
		return ErrDenied
	}
	conn, ok := r.Context().Value(connectionKey{}).(*managedConn)
	if !ok {
		return nil
	} // isolated handler tests have no TCP listener
	if conn.runtime != s.runtime {
		return ErrDenied
	}
	s.runtime.mu.Lock()
	defer s.runtime.mu.Unlock()
	if old := s.runtime.connections[conn]; old != nil && (old.node != node || old.method != "legacy") {
		return ErrDenied
	}
	s.runtime.connections[conn] = &connectionBinding{node: node, method: "legacy"}
	return nil
}
func (s *Service) CloseConnections(node, keepSerial string) {
	s.runtime.mu.Lock()
	var closeList []*managedConn
	for conn, binding := range s.runtime.connections {
		if binding != nil && binding.node == node && (keepSerial == "" || binding.method != "mtls" || binding.serial != keepSerial) {
			closeList = append(closeList, conn)
		}
	}
	if keepSerial == "" {
		delete(s.runtime.control, node)
	} else if chain := s.runtime.control[node]; len(chain) > 0 {
		certs, err := pki.ParseCertificateBundlePEM(chain)
		if err != nil || pki.CanonicalSerialHex(certs[0].SerialNumber) != keepSerial {
			delete(s.runtime.control, node)
		}
	}
	s.runtime.mu.Unlock()
	for _, conn := range closeList {
		_ = conn.Close()
	}
}
func (s *Service) ConnectionModes(node string) []string {
	s.runtime.mu.Lock()
	defer s.runtime.mu.Unlock()
	modes := map[string]bool{}
	for _, binding := range s.runtime.connections {
		if binding != nil && binding.node == node {
			modes[binding.method] = true
		}
	}
	var result []string
	for _, method := range []string{"legacy", "mtls"} {
		if modes[method] {
			result = append(result, method)
		}
	}
	return result
}
func (s *Service) RecordControlIdentity(ctx context.Context) error {
	identity := FromContext(ctx)
	if identity == nil || identity.service != s {
		return ErrDenied
	}
	if ctx.Value(dispatchIdentityKey{}) != s {
		s.authorization.RLock()
		defer s.authorization.RUnlock()
	}
	if err := identity.Revalidate(ctx); err != nil {
		return err
	}
	s.runtime.mu.Lock()
	s.runtime.control[identity.NodeUUID()] = identity.ChainPEM()
	s.runtime.mu.Unlock()
	return nil
}
func (s *Service) controlChain(node string) []byte {
	s.runtime.mu.Lock()
	defer s.runtime.mu.Unlock()
	return append([]byte(nil), s.runtime.control[node]...)
}
func (s *Service) CanControl(node string) bool {
	chain := s.controlChain(node)
	if len(chain) == 0 {
		return false
	}
	_, err := s.Verify(context.Background(), chain, false, time.Now().UTC())
	return err == nil
}
func (s *Service) WithControl(ctx context.Context, node string, fn func() error) error {
	s.authorization.RLock()
	defer s.authorization.RUnlock()
	chain := s.controlChain(node)
	if len(chain) == 0 || s.pki == nil {
		return ErrDenied
	}
	return s.pki.WithVerifiedClient(ctx, chain, time.Now().UTC(), func(identity *pki.VerifiedIdentity) error {
		if identity.NodeUUID != node {
			return ErrDenied
		}
		if err := s.checkRetirement(identity.NodeUUID, identity.SerialNumber, time.Now().UTC()); err != nil {
			return err
		}
		mode, err := s.modeAndFenceTx(s.db.WithContext(ctx), node)
		if err != nil || mode.Mode != ModeMTLSOnly {
			return ErrDenied
		}
		return fn()
	})
}
func (r *connectionRuntime) watch(ctx context.Context) {
	defer close(r.done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = r.service.RetireDueRenewals(ctx, time.Now().UTC())
			r.mu.Lock()
			snapshot := map[*managedConn]connectionBinding{}
			for conn, binding := range r.connections {
				if binding != nil {
					snapshot[conn] = *binding
				}
			}
			r.mu.Unlock()
			for conn, binding := range snapshot {
				valid := false
				if binding.method == "legacy" {
					valid = r.service.AllowLegacy(ctx, binding.node)
				} else {
					_, err := r.service.Verify(ctx, binding.chain, true, time.Now().UTC())
					valid = err == nil
				}
				if !valid {
					_ = conn.Close()
				}
			}
			r.mu.Lock()
			control := map[string][]byte{}
			for node, chain := range r.control {
				control[node] = append([]byte(nil), chain...)
			}
			r.mu.Unlock()
			for node, chain := range control {
				if _, err := r.service.Verify(ctx, chain, false, time.Now().UTC()); err != nil {
					r.mu.Lock()
					removed := string(r.control[node]) == string(chain)
					if removed {
						delete(r.control, node)
					}
					r.mu.Unlock()
					if !removed {
						continue
					}
					r.service.gate.RLock()
					hook := r.service.onChange
					r.service.gate.RUnlock()
					if hook != nil {
						hook(node, "")
					}
				}
			}
		}
	}
}
func VerifyContext(ctx context.Context) error {
	identity := FromContext(ctx)
	if identity == nil {
		return errors.New("verified machine context required")
	}
	return identity.Revalidate(ctx)
}

type dispatchIdentityKey struct{}

// WithIdentity holds the local mode barrier and cross-process PKI read lock
// through a bounded message/result dispatch. Long polls wait before entering it.
func (s *Service) WithIdentity(ctx context.Context, fn func(context.Context) error) error {
	identity := FromContext(ctx)
	if identity == nil || identity.service != s || s.pki == nil {
		return ErrDenied
	}
	s.authorization.RLock()
	defer s.authorization.RUnlock()
	return s.pki.WithVerifiedClient(ctx, identity.chain, time.Now().UTC(), func(verified *pki.VerifiedIdentity) error {
		if verified.NodeUUID != identity.NodeUUID() {
			return ErrDenied
		}
		if err := s.checkRetirement(verified.NodeUUID, verified.SerialNumber, time.Now().UTC()); err != nil {
			return err
		}
		mode, err := s.modeAndFenceTx(s.db.WithContext(ctx), verified.NodeUUID)
		if err != nil || mode.Mode != ModeMTLSOnly {
			return ErrDenied
		}
		return fn(context.WithValue(ctx, dispatchIdentityKey{}, s))
	})
}
func (s *Service) WithLegacy(ctx context.Context, node string, fn func(context.Context) error) error {
	s.authorization.RLock()
	defer s.authorization.RUnlock()
	if !s.AllowLegacy(ctx, node) {
		return ErrDenied
	}
	return fn(ctx)
}
func AuthorizeContext(ctx context.Context, node string, fn func(context.Context) error) error {
	if identity := FromContext(ctx); identity != nil {
		if identity.NodeUUID() != node {
			return ErrDenied
		}
		return identity.service.WithIdentity(ctx, fn)
	}
	if service := Default(); service != nil {
		return service.WithLegacy(ctx, node, fn)
	}
	return fn(ctx) // isolated legacy handler tests; normal server bootstrap installs Service
}

func (c *IdentityContext) RecordControl(ctx context.Context) error {
	return c.service.RecordControlIdentity(ctx)
}

func (s *Service) CloseSerialConnections(node, serial string) {
	s.runtime.mu.Lock()
	var conns []*managedConn
	for conn, binding := range s.runtime.connections {
		if binding != nil && binding.node == node && binding.serial == serial {
			conns = append(conns, conn)
		}
	}
	s.runtime.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}
