package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/colab"
	"colaunch/internal/i18n"
	"colaunch/internal/plugins"
)

// Share checks have no access to the Colab HTTP client, its transport or
// credentials. They go straight to the public origin, even if forwarding
// the same port on 127.0.0.1 failed.
var publicShareHTTP = &http.Client{
	Transport: &http.Transport{DisableKeepAlives: true},
	Timeout:   5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func shareProbePath(port plugins.Port) string {
	if port.Kind == PortGateway {
		return gatewayHealth
	}
	if port.Kind == plugins.PortComfy {
		return "/system_stats"
	}
	// Only check the configured path. Queries and fragments may contain
	// credentials. Setting the URL's Path later keeps the host fixed.
	path := port.Path
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return (&url.URL{Path: path}).EscapedPath()
	}
	return (&url.URL{Path: decoded, RawPath: path}).EscapedPath()
}

func probePublicShare(ctx context.Context, client *http.Client, base, path string, kind plugins.PortKind) (int, error) {
	if !agent.ValidShareURL(base) {
		return 0, errors.New(i18n.T("share.invalid_address"))
	}
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#") {
		return 0, errors.New(i18n.T("share.invalid_probe_path"))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	switch {
	case strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge"):
		return status, errors.New(i18n.F("share.edge_challenge", status))
	case kind == PortGateway:
		scheme, _, _ := strings.Cut(strings.TrimSpace(resp.Header.Get("WWW-Authenticate")), " ")
		if path != gatewayHealth || status != http.StatusUnauthorized || resp.Header.Get("X-Colaunch-Gateway") != "1" || !strings.EqualFold(scheme, "Bearer") {
			return status, errors.New(i18n.F("gateway.unverified", status))
		}
	case status < 200 || status >= 400 || (kind == plugins.PortComfy && status >= 300):
		return status, errors.New(i18n.F("share.http_unconfirmed", status))
	case kind == plugins.PortComfy:
		const maxStats = 256 << 10
		var stats struct {
			System map[string]any `json:"system"`
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxStats+1))
		if err != nil {
			return status, err
		}
		if len(body) > maxStats || json.Unmarshal(body, &stats) != nil || stats.System == nil {
			return status, errors.New(i18n.T("share.comfy_unconfirmed"))
		}
	}
	return status, nil
}

func checkPublicShare(ctx context.Context, base string, port plugins.Port, shell func(context.Context) (colab.Transport, error)) (int, error) {
	path := shareProbePath(port)
	var status int
	var err error
	// Give a newly registered tunnel a few seconds to become reachable.
	// These attempts only read the URL and never restart cloudflared.
	for attempt := 0; attempt < 3; attempt++ {
		status, err = probePublicShare(ctx, publicShareHTTP, base, path, port.Kind)
		if err == nil {
			return status, nil
		}
		if !agent.ValidShareURL(base) || (status != 0 && status != 502 && status != 503 && status != 504 && status != 530) {
			break
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if !agent.ValidShareURL(base) {
		return 0, err
	}
	if status == 0 {
		err = errors.New(i18n.F("share.app_unreachable", err))
	}
	if port.Kind == plugins.PortOpenAI && (status == 401 || status == 403) {
		err = errors.Join(err, errors.New(i18n.T("share.api_anonymous")))
	}
	// An HTTP error from the public URL alone cannot tell us whether the
	// origin is down. Check it directly from Colab, on a separate budget.
	originCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	sh, shellErr := shell(originCtx)
	if shellErr != nil {
		return status, errors.Join(err, errors.New(i18n.F("share.origin_unchecked", shellErr)))
	}
	originStatus, originErr := agent.ProbeShareOrigin(originCtx, sh, port.Remote, path)
	if originErr != nil {
		return status, errors.Join(err, errors.New(i18n.F("share.origin_unconfirmed", originErr)))
	}
	return status, errors.Join(err, errors.New(i18n.F("share.origin_answered", originStatus)))
}
