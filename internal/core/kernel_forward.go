package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

type kernelRelay interface {
	DialPort(context.Context, int) (net.Conn, error)
	Close() error
	Done() <-chan struct{}
}

type kernelRelayOpener func(context.Context, *colab.Connection, *http.Client, ...int) (kernelRelay, error)

// kernelForwards owns one relay for all HTTP forwards of this assignment.
// Its lifetime and in-flight open are independent of the SSH/terminal gate.
type kernelForwards struct {
	gen     int
	rid     string
	ports   []int
	account *Account
	ctx     context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	link    *kernelLink
	opening *kernelOpen
}

type kernelOpen struct {
	done chan struct{}
	err  error
}

type kernelLink struct{ kernelRelay }

func (k *kernelLink) alive() bool {
	if k == nil {
		return false
	}
	select {
	case <-k.Done():
		return false
	default:
		return true
	}
}

func (m *Manager) kernelForwards(s *Session, a *Account, gen int, ports []int) *kernelForwards {
	s.mu.Lock()
	if s.gen != gen || s.stopping || m.ctx.Err() != nil {
		s.mu.Unlock()
		return nil
	}
	previous := s.kernel
	if previous != nil && previous.matches(s) {
		s.mu.Unlock()
		return previous
	}
	ctx, cancel := context.WithCancel(m.ctx)
	k := &kernelForwards{gen: gen, rid: s.rid, ports: ports, account: a, ctx: ctx, cancel: cancel}
	s.kernel = k
	s.mu.Unlock()
	previous.close()
	return k
}

// matches is called with s.mu held.
func (k *kernelForwards) matches(s *Session) bool {
	return s.kernel == k && s.gen == k.gen && s.rid == k.rid && !s.stopping
}

func (k *kernelForwards) current(s *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return k.matches(s) && k.ctx.Err() == nil
}

func (k *kernelForwards) active() *kernelLink {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ctx.Err() == nil && k.link.alive() {
		return k.link
	}
	return nil
}

func (k *kernelForwards) close() {
	if k == nil {
		return
	}
	k.cancel()
	k.mu.Lock()
	link := k.link
	k.link = nil
	k.mu.Unlock()
	if link != nil {
		link.Close()
	}
}

func (m *Manager) acquireKernel(ctx context.Context, s *Session, k *kernelForwards) (*kernelLink, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !k.current(s) {
		return nil, errReplaced
	}
	k.mu.Lock()
	if k.ctx.Err() != nil {
		k.mu.Unlock()
		return nil, errReplaced
	}
	if k.link.alive() {
		link := k.link
		k.mu.Unlock()
		return link, nil
	}
	pending := k.opening
	if pending == nil {
		pending = &kernelOpen{done: make(chan struct{})}
		k.opening = pending
		go m.openSessionKernel(s, k, pending)
	}
	k.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-k.ctx.Done():
		return nil, errReplaced
	case <-pending.done:
		if pending.err != nil {
			return nil, pending.err
		}
		if link := k.active(); link != nil {
			return link, nil
		}
		return nil, errors.New(i18n.T("forward.kernel_disconnected"))
	}
}

func (m *Manager) openSessionKernel(s *Session, k *kernelForwards, pending *kernelOpen) {
	// A client going away must not cancel an open shared with other ports.
	ctx, cancel := context.WithTimeout(k.ctx, kernelDialTimeout)
	defer cancel()
	link, err := m.openKernelWithAuth(ctx, s, k)
	var previous *kernelLink
	k.mu.Lock()
	if !k.current(s) {
		err = errReplaced
	} else if err == nil {
		err = ctx.Err()
		if err == nil && !link.alive() {
			err = errors.New(i18n.T("forward.kernel_disconnected"))
		}
	}
	if err == nil {
		previous, k.link = k.link, link
	}
	pending.err, k.opening = err, nil
	close(pending.done)
	k.mu.Unlock()
	if err != nil {
		if link != nil {
			link.Close()
		}
		return
	}
	if previous != nil {
		previous.Close()
	}
	m.logf(s, "%s", i18n.T("forward.kernel"))
	m.observeKernelForwards(s, k, link)
}

func (m *Manager) openKernelWithAuth(ctx context.Context, s *Session, k *kernelForwards) (*kernelLink, error) {
	credentials, err := k.credentials(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	open := m.openKernel
	if open == nil {
		open = func(ctx context.Context, c *colab.Connection, client *http.Client, ports ...int) (kernelRelay, error) {
			r, err := colab.OpenKernelRelayForPorts(ctx, c, client, ports...)
			if err != nil {
				return nil, err
			}
			return r, nil
		}
	}
	r, err := open(ctx, credentials, m.http, k.ports...)
	// Only the relay handshake can reject runtime proxy authentication.
	// An HTTP status carried inside a forwarded stream belongs to the app.
	if kernelUnauthorized(err) && ctx.Err() == nil {
		credentials, err = k.credentials(ctx, s, credentials)
		if err != nil {
			return nil, err
		}
		r, err = open(ctx, credentials, m.http, k.ports...)
	}
	if err != nil {
		return nil, err
	}
	return &kernelLink{r}, nil
}

func kernelUnauthorized(err error) bool {
	var api *colab.APIError
	return proxyUnauthorized(err) || errors.Is(err, colab.ErrRuntimeProxyAuth) ||
		(errors.As(err, &api) && api.Status == http.StatusForbidden)
}

// credentials refreshes only the same runtime. Opens are serialized by the
// relay's pending operation, so a failed parallel dial shares one refresh.
func (k *kernelForwards) credentials(ctx context.Context, s *Session, rejected *colab.Connection) (*colab.Connection, error) {
	usable := func(c *colab.Connection) bool {
		return c != nil && c != rejected && (c.ExpireTime.IsZero() || time.Until(c.ExpireTime) >= time.Minute)
	}
	s.mu.Lock()
	if !k.matches(s) || ctx.Err() != nil {
		s.mu.Unlock()
		return nil, errReplaced
	}
	old := s.conn
	s.mu.Unlock()
	if k.rid == "" {
		return nil, errors.New(i18n.T("forward.no_runtime"))
	}
	if usable(old) {
		return old, nil
	}
	if k.account == nil || k.account.Client == nil {
		return nil, errors.New(i18n.T("forward.no_runtime"))
	}
	fresh, err := runtimeConnection(ctx, k.account.Client, k.rid)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !k.matches(s) || ctx.Err() != nil {
		return nil, errReplaced
	}
	// A control operation may have refreshed credentials in the meantime.
	if s.conn != old && usable(s.conn) {
		return s.conn, nil
	}
	s.conn = fresh
	return fresh, nil
}

const kernelDialTimeout = 30 * time.Second

func (m *Manager) dialKernelForward(ctx context.Context, s *Session, k *kernelForwards, port int) (net.Conn, error) {
	for attempt := 0; ; attempt++ {
		link, err := m.acquireKernel(ctx, s, k)
		if err != nil {
			return nil, err
		}
		conn, err := link.DialPort(ctx, port)
		if err == nil {
			if !k.current(s) {
				conn.Close()
				return nil, errReplaced
			}
			return conn, nil
		}
		if attempt == 1 || link.alive() || ctx.Err() != nil {
			return nil, err
		}
	}
}
