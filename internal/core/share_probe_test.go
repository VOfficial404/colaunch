package core

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

const testShareURL = "https://assigned.trycloudflare.com"

type shareTestTransport struct {
	run func(string) (string, int, error)
}

func (s *shareTestTransport) Run(_ context.Context, cmd string) (string, int, error) {
	if s.run != nil {
		return s.run(cmd)
	}
	return "", 0, nil
}
func (*shareTestTransport) Upload(context.Context, string, []byte) error { return nil }
func (*shareTestTransport) Close() error                                 { return nil }
func (*shareTestTransport) Done() <-chan struct{}                        { return nil }

type shareRoundTrip func(*http.Request) (*http.Response, error)

func (f shareRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func localShareHTTP(t *testing.T, handler http.HandlerFunc) *http.Client {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	client := *publicShareHTTP
	transport := srv.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "assigned.trycloudflare.com:443" {
			return nil, errors.New("test refused dial to " + address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	transport.TLSClientConfig.ServerName = "example.com"
	client.Transport = transport
	t.Cleanup(transport.CloseIdleConnections)
	return &client
}

func TestPublicShareProbeHTTPS(t *testing.T) {
	var requests atomic.Int32
	client := localShareHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS == nil || r.Method != http.MethodGet || r.Host != "assigned.trycloudflare.com" {
			t.Errorf("unexpected public request: %s %s", r.Method, r.Host)
		}
		for _, h := range []string{"Cookie", "Authorization", "X-Colab-Token", "X-Colab-Proxy-Token", "X-Api-Key"} {
			if r.Header.Get(h) != "" {
				t.Errorf("sent %s", h)
			}
		}
		if r.URL.RawQuery != "" {
			t.Error("sent the configured query")
		}
		switch r.URL.EscapedPath() {
		case "/system_stats":
			io.WriteString(w, `{"system":{"comfyui_version":"0.46.0"},"devices":[]}`)
		case "/page%2Fone":
			w.Header().Set("Location", "/must-not-follow")
			w.WriteHeader(http.StatusFound)
		default:
			t.Errorf("unexpected path %s", r.URL.EscapedPath())
		}
	})
	for _, tc := range []struct {
		kind plugins.PortKind
		path string
		want int
	}{
		{plugins.PortComfy, "/not-stats", 200},
		{plugins.PortWeb, "/page%2Fone?api_key=secret#fragment", 302},
	} {
		path := shareProbePath(plugins.Port{Kind: tc.kind, Path: tc.path})
		if got, err := probePublicShare(context.Background(), client, testShareURL, path, tc.kind); err != nil || got != tc.want {
			t.Errorf("probe %s = %d, %v", tc.kind, got, err)
		}
	}
	for _, raw := range []string{"http://assigned.trycloudflare.com", "https://api.trycloudflare.com", testShareURL + ".example", testShareURL + "@example.com"} {
		if _, err := probePublicShare(context.Background(), client, raw, "/", plugins.PortWeb); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, path := range []string{"@example.com", "/?api_key=secret", "/#fragment"} {
		if _, err := probePublicShare(context.Background(), client, testShareURL, path, plugins.PortWeb); err == nil {
			t.Errorf("accepted unsafe path %q", path)
		}
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("made %d requests, want 2", got)
	}
}

func TestPublicShareProbeResponseKinds(t *testing.T) {
	for _, tc := range []struct {
		name, body, challenge string
		kind                  plugins.PortKind
		status                int
		wantErr               bool
	}{
		{"Web accepts HTML", "<html>ok</html>", "", plugins.PortWeb, 200, false},
		{"ComfyUI requires stats", "<html>ok</html>", "", plugins.PortComfy, 200, true},
		{"ComfyUI requires bounded stats", `{"system":{}}` + strings.Repeat(" ", 256<<10), "", plugins.PortComfy, 200, true},
		{"ComfyUI does not treat redirects as stats", "", "", plugins.PortComfy, 302, true},
		{"Web reports an HTTP error without assuming the service is down", "", "", plugins.PortWeb, 404, true},
		{"Cloudflare browser challenge", "<html>verify</html>", "challenge", plugins.PortWeb, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: shareRoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Cf-Mitigated": {tc.challenge}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			status, err := probePublicShare(context.Background(), client, testShareURL, "/", tc.kind)
			if status != tc.status || (err != nil) != tc.wantErr {
				t.Fatalf("probe = %d, %v", status, err)
			}
		})
	}
}

func TestPublicLinkKeepsFailedAddressAndCanRecheckOrClose(t *testing.T) {
	m := managerWith(t, &colab.Quota{Tier: "PRO", Balance: 50})
	m.Settings.Risky.PublicLinks = true
	await := forwardPosts(t, m)
	var starts, probes, originChecks, stops atomic.Int32
	var failClose atomic.Bool
	failClose.Store(true)
	sh := &shareTestTransport{run: func(cmd string) (string, int, error) {
		if strings.Contains(cmd, " curl ") || strings.HasPrefix(cmd, "curl ") {
			originChecks.Add(1)
			if !strings.Contains(cmd, "http://127.0.0.1:8188/system_stats") {
				t.Errorf("wrong Colab origin check: %q", cmd)
			}
			return "000", 7, nil
		}
		return "", 0, nil
	}}
	port := plugins.Port{Remote: 8188, Kind: plugins.PortComfy}
	s := &Session{Phase: PhaseRunning, shell: sh, Result: &plugins.Result{Ports: []plugins.Port{port}}}
	s.Account = m.Settings.ActiveAccount
	oldOpen, oldStop, oldClient := openShare, stopShare, publicShareHTTP
	t.Cleanup(func() { openShare, stopShare, publicShareHTTP = oldOpen, oldStop, oldClient })
	openShare = func(_ context.Context, transport colab.Transport, remote int) (string, error) {
		starts.Add(1)
		if transport != sh || remote != port.Remote {
			t.Error("launch did not use the Colab control transport")
		}
		return testShareURL, errors.New(i18n.T("share.edge_unconfirmed"))
	}
	stopShare = func(context.Context, colab.Transport, int) error {
		stops.Add(1)
		if failClose.Load() {
			return errors.New("stop transport dropped")
		}
		return nil
	}
	publicShareHTTP = localShareHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/system_stats" {
			t.Errorf("wrong public URL path %q", r.URL.Path)
		}
		if probes.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, `{"system":{}}`)
	})
	var notified []string
	m.Notify = func(_, _, text string) { notified = append(notified, text) }
	if err := m.StartPublicLink(s, port.Remote); err != nil {
		t.Fatal(err)
	}
	l := s.PublicLink(port.Remote)
	await(func() bool { return !l.Starting && !l.Checking })
	if l.Verified || l.URL != testShareURL || !l.Live() || len(notified) != 1 {
		t.Fatalf("failed probe did not retain the live address and surface a diagnostic: %+v, %v", l, notified)
	}
	for _, want := range []string{i18n.T("share.edge_unconfirmed"), i18n.F("share.http_unconfirmed", 404), i18n.F("share.origin_curl", 7)} {
		if !strings.Contains(l.Err, want) || !strings.Contains(notified[0], want) {
			t.Errorf("missing diagnostic %q in %q", want, l.Err)
		}
	}
	m.CheckPublicLink(s, port.Remote)
	await(func() bool { return !l.Checking })
	if !l.Verified || l.Err != "" || starts.Load() != 1 || probes.Load() != 2 || originChecks.Load() != 1 {
		t.Fatalf("recheck did not independently verify the same tunnel: %+v, starts %d, probes %d, origin checks %d", l, starts.Load(), probes.Load(), originChecks.Load())
	}
	m.StopPublicLink(s, port.Remote)
	await(func() bool { return !l.Stopping })
	if l.URL != testShareURL || !strings.Contains(l.Err, "stop transport dropped") {
		t.Fatalf("failed close lost the address or its diagnostic: %+v", l)
	}
	failClose.Store(false)
	m.StopPublicLink(s, port.Remote)
	await(func() bool { return s.PublicLink(port.Remote) == nil })
	if stops.Load() != 2 || starts.Load() != 1 {
		t.Fatalf("started %d and stopped %d times", starts.Load(), stops.Load())
	}
}

func TestPublicShareAppNetworkFailurePreservesOriginEvidence(t *testing.T) {
	old := publicShareHTTP
	t.Cleanup(func() { publicShareHTTP = old })
	publicShareHTTP = &http.Client{Timeout: time.Second, Transport: shareRoundTrip(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("test DNS failure")
	})}
	sh := &shareTestTransport{run: func(string) (string, int, error) { return "200", 0, nil }}
	status, err := checkPublicShare(context.Background(), testShareURL, plugins.Port{Remote: 8188, Kind: plugins.PortWeb}, func(context.Context) (colab.Transport, error) {
		return sh, nil
	})
	if status != 0 || err == nil || !strings.Contains(err.Error(), "test DNS failure") || !strings.Contains(err.Error(), i18n.F("share.origin_answered", 200)) {
		t.Fatalf("got %d, %v", status, err)
	}
}
