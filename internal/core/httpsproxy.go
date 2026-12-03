package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

// HTTP ports reach the runtime through Colab's runtime proxy, whose host's
// first DNS label starts with the port (https://8080-m-s-….prod.colab.dev),
// instead of SSH channels or the terminal. Whether the proxy token is
// accepted for ports other than 8080 is not documented, so each port is
// probed once per runtime and generation and falls back to SSH.
const (
	routeProbe = iota // not decided: try HTTPS
	routeHTTPS        // the HTTPS proxy answered the check
	routeSSH          // the HTTPS proxy failed: use the SSH or terminal forward
)

var (
	// httpsProbeTimeout bounds the first check through the HTTPS proxy,
	// before the SSH path gets its own time.
	httpsProbeTimeout = 20 * time.Second
	// Responses may stream for as long as they like, but their headers come
	// within this. An OpenAI-compatible API answers a request without
	// streaming only once the whole completion is generated.
	httpsHeaderTimeout    = 60 * time.Second
	httpsAPIHeaderTimeout = 10 * time.Minute
)

func httpPort(k plugins.PortKind) bool {
	return k == plugins.PortComfy || k == plugins.PortWeb || k == plugins.PortOpenAI
}

// httpsRoute is how connections to port are forwarded for this runtime and
// generation.
func (s *Session) httpsRoute(gen, port int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen || s.httpsGen != gen || s.httpsRID != s.rid {
		return routeProbe
	}
	return s.httpsRoutes[port]
}

// setHTTPSRoute reports whether the route changed.
func (s *Session) setHTTPSRoute(gen, port, route int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		return false
	}
	if s.httpsRoutes == nil || s.httpsGen != gen || s.httpsRID != s.rid {
		s.httpsRoutes, s.httpsGen, s.httpsRID = map[int]int{}, gen, s.rid
	}
	if s.httpsRoutes[port] == route {
		return false
	}
	s.httpsRoutes[port] = route
	return true
}

// httpsStatus is an HTTP error status from the runtime proxy or the service.
type httpsStatus int

func (e httpsStatus) Error() string { return fmt.Sprintf("HTTP %d", int(e)) }

type inboundHostKey struct{}

// httpsProxy serves one forwarded port's local connections as HTTP and
// sends the requests to the port's runtime proxy address.
type httpsProxy struct {
	m    *Manager
	s    *Session
	a    *Account
	gen  int
	port int

	handler *httputil.ReverseProxy
	base    http.RoundTripper

	mu      sync.Mutex
	failure error  // the last exchange's failure, nil after a success
	logged  string // the last failure logged
}

var discardLog = log.New(io.Discard, "", 0)

func (m *Manager) newHTTPSProxy(s *Session, a *Account, gen int, p plugins.Port) *httpsProxy {
	timeout := httpsHeaderTimeout
	if p.Kind == plugins.PortOpenAI {
		timeout = httpsAPIHeaderTimeout
	}
	x := &httpsProxy{m: m, s: s, a: a, gen: gen, port: p.Remote, base: m.httpsTransport(timeout)}
	x.handler = &httputil.ReverseProxy{
		Rewrite:        x.rewrite,
		Transport:      x,
		FlushInterval:  -1, // server-sent events and other streams pass through as written
		ModifyResponse: x.modifyResponse,
		ErrorHandler:   x.errorHandler,
		ErrorLog:       discardLog,
	}
	return x
}

// httpsTransport uses the TLS and proxy settings of the manager's client,
// without its overall timeout, and HTTP/1.1 so that upgrades work.
func (m *Manager) httpsTransport(headerTimeout time.Duration) *http.Transport {
	var t *http.Transport
	if m.http != nil {
		if base, ok := m.http.Transport.(*http.Transport); ok {
			t = base.Clone()
		}
	}
	if t == nil {
		t = http.DefaultTransport.(*http.Transport).Clone()
	}
	t.ForceAttemptHTTP2 = false
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	if t.TLSClientConfig != nil {
		t.TLSClientConfig = t.TLSClientConfig.Clone()
		t.TLSClientConfig.NextProtos = nil
	}
	t.ResponseHeaderTimeout = headerTimeout
	t.IdleConnTimeout = 90 * time.Second
	t.MaxIdleConnsPerHost = 8
	return t
}

// dial is one local connection, served as HTTP by the proxy.
func (x *httpsProxy) dial() io.ReadWriteCloser {
	local, served := net.Pipe()
	l := &oneConn{c: make(chan net.Conn, 1), done: make(chan struct{})}
	l.c <- &closingConn{Conn: served, l: l}
	srv := &http.Server{Handler: x.handler, ReadHeaderTimeout: time.Minute, ErrorLog: discardLog}
	go srv.Serve(l)
	return local
}

// oneConn is a listener of one connection, closed with it.
type oneConn struct {
	c    chan net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneConn) Accept() (net.Conn, error) {
	select {
	case c := <-l.c:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *oneConn) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *oneConn) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

type closingConn struct {
	net.Conn
	l *oneConn
}

func (c *closingConn) Close() error {
	c.l.Close()
	return c.Conn.Close()
}

// rewrite strips what must not reach Colab: the client's X-Colab headers
// (the credentials are added per attempt), cookies, which on 127.0.0.1
// belong to any local port, and X-Forwarded-* (Rewrite drops them). The
// Authorization header is the service's, as an OpenAI API key, and passes.
func (x *httpsProxy) rewrite(pr *httputil.ProxyRequest) {
	pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "https", "runtime.invalid", ""
	for k := range pr.Out.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Colab-") {
			delete(pr.Out.Header, k)
		}
	}
	pr.Out.Header.Del("Cookie")
	// A same-origin browser request would carry Origin: http://127.0.0.1:…,
	// which ComfyUI rejects when it differs from Host. Cross-origin
	// requests keep theirs so the service can still refuse them.
	if o := pr.In.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err == nil && u.Host != "" && strings.EqualFold(u.Host, pr.In.Host) {
			pr.Out.Header.Del("Origin")
		}
	}
	pr.Out = pr.Out.WithContext(context.WithValue(pr.Out.Context(), inboundHostKey{}, pr.In.Host))
}

// RoundTrip sends a request with the session's proxy credentials. On 401
// or 403 it refreshes the same runtime's credentials and sends a request
// without a body once more.
func (x *httpsProxy) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	conn, err := x.connection(ctx, nil)
	if err != nil {
		x.record(err)
		return nil, err
	}
	resp, err := x.send(req, conn)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) &&
		(req.Body == nil || req.Body == http.NoBody) {
		if fresh, ferr := x.connection(ctx, conn); ferr == nil {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			resp, err = x.send(req, fresh)
		}
	}
	if err != nil {
		x.record(err)
		return nil, err
	}
	if resp.StatusCode >= 400 {
		x.record(httpsStatus(resp.StatusCode))
	} else {
		x.record(nil)
	}
	return resp, nil
}

func (x *httpsProxy) send(req *http.Request, conn *colab.Connection) (*http.Response, error) {
	u, err := colab.PortURL(conn, x.port)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = u.Scheme, u.Host, ""
	colab.SetProxyHeaders(out.Header, conn)
	return x.base.RoundTrip(out)
}

func connectionUsable(c *colab.Connection) bool {
	return c != nil && (c.ExpireTime.IsZero() || time.Until(c.ExpireTime) >= time.Minute)
}

// connection is the session's runtime connection. With stale, the one the
// proxy refused, it fetches new credentials for the same runtime unless
// another request already did, and stores them for the session.
func (x *httpsProxy) connection(ctx context.Context, stale *colab.Connection) (*colab.Connection, error) {
	s := x.s
	current := func() (*colab.Connection, string, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.gen != x.gen {
			return nil, "", errReplaced
		}
		return s.conn, s.rid, nil
	}
	reuse := func(c *colab.Connection) bool {
		if stale == nil {
			return connectionUsable(c)
		}
		return c != nil && c != stale
	}
	conn, _, err := current()
	if err != nil || reuse(conn) {
		return conn, err
	}
	s.connRefresh.Lock()
	defer s.connRefresh.Unlock()
	conn, id, err := current()
	if err != nil || reuse(conn) {
		return conn, err
	}
	if id == "" || x.a == nil || x.a.Client == nil {
		return nil, errors.New("the session has no runtime")
	}
	fresh, err := runtimeConnection(ctx, x.a.Client, id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != x.gen || s.rid != id {
		return nil, errReplaced
	}
	s.conn = fresh
	return fresh, nil
}

// modifyResponse keeps Colab's cookies and headers from the browser and
// points redirects to the proxy's host back at the local address.
func (x *httpsProxy) modifyResponse(resp *http.Response) error {
	resp.Header.Del("Set-Cookie")
	for k := range resp.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), "X-Colab-") {
			delete(resp.Header, k)
		}
	}
	if loc := resp.Header.Get("Location"); loc != "" && resp.Request != nil {
		if u, err := url.Parse(loc); err == nil && u.IsAbs() && strings.EqualFold(u.Hostname(), resp.Request.URL.Hostname()) {
			in, _ := resp.Request.Context().Value(inboundHostKey{}).(string)
			resp.Header.Set("Location", localLocation(u, in))
		}
	}
	return nil
}

// localLocation is u on the local listener: absolute for a loopback Host,
// otherwise relative, so a local tunnel's own hostname keeps working.
func localLocation(u *url.URL, inbound string) string {
	out := &url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, ForceQuery: u.ForceQuery, Fragment: u.Fragment, RawFragment: u.RawFragment}
	if out.Path == "" {
		out.Path = "/"
	}
	host := inbound
	if h, _, err := net.SplitHostPort(inbound); err == nil {
		host = h
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); (ip != nil && ip.IsLoopback()) || strings.EqualFold(host, "localhost") {
		out.Scheme, out.Host = "http", inbound
	}
	return out.String()
}

func (x *httpsProxy) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		reason := httpsReason(err)
		x.mu.Lock()
		first := reason != x.logged
		x.logged = reason
		x.mu.Unlock()
		if first {
			x.m.logf(x.s, "%s", i18n.F("forward.https_error", x.port, reason))
		}
	}
	w.WriteHeader(http.StatusBadGateway)
}

func (x *httpsProxy) record(err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.failure = err
	if err == nil {
		x.logged = ""
	}
}

func (x *httpsProxy) lastFailure() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.failure
}

// httpsReason names why the HTTPS proxy failed, without request details.
func httpsReason(err error) string {
	var status httpsStatus
	var dns *net.DNSError
	var netErr net.Error
	var verify *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.Is(err, colab.ErrNoPortURL):
		return i18n.T("forward.https_no_port")
	case errors.As(err, &dns):
		return i18n.T("forward.https_dns")
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		return i18n.T("forward.https_timeout")
	case errors.As(err, &verify) || errors.As(err, &unknownCA) || errors.As(err, &hostname) ||
		errors.As(err, &record) || errors.As(err, &alert):
		return i18n.T("forward.https_tls")
	}
	return errText(err)
}

// probeHTTPSPort runs check through the local listener while the port is
// not on SSH, and records which route the port takes.
func (m *Manager) probeHTTPSPort(s *Session, f *ForwardState, gen int, check func(context.Context) error) error {
	x, port := f.https, f.Port.Remote
	x.record(nil)
	ctx, cancel := context.WithTimeout(m.ctx, httpsProbeTimeout)
	err := check(ctx)
	cancel()
	if !s.currentGeneration(gen) || m.ctx.Err() != nil {
		return errReplaced
	}
	if err == nil {
		if s.setHTTPSRoute(gen, port, routeHTTPS) {
			m.logf(s, "%s", i18n.F("forward.https", port))
		}
		return nil
	}
	cause := x.lastFailure()
	if cause == nil {
		cause = err
	}
	if s.setHTTPSRoute(gen, port, routeSSH) {
		m.logf(s, "%s", i18n.F("forward.https_fallback", port, httpsReason(cause)))
	}
	return err
}

// probeHTTPS checks a web or API port, which has no check of its own,
// through the HTTPS proxy once. A status of 400 or above selects SSH.
func (m *Manager) probeHTTPS(s *Session, f *ForwardState, gen int) {
	if f.https == nil || f.f == nil || f.probing || s.httpsRoute(gen, f.Port.Remote) != routeProbe {
		return
	}
	f.probing = true
	path := f.Port.Path
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	target := "http://" + f.f.Local + path
	go func() {
		m.probeHTTPSPort(s, f, gen, func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if err != nil {
				return err
			}
			resp, err := localForwardHTTP.Do(req)
			if err != nil {
				return err
			}
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode >= 400 {
				return httpsStatus(resp.StatusCode)
			}
			return nil
		})
		m.Post(func() { f.probing = false })
	}()
}
