package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"colaunch/internal/i18n"
)

// A log as cloudflared 2025.x writes it to stderr, after the script's
// lines, with a failed first request to api.trycloudflare.com.
const cloudflaredLog = `@@SHARE old@@
@@SHARE-RUN old@@
2025-03-01T09:12:01Z INF |  https://stale-old-tunnel-here.trycloudflare.com                                  |
@@SHARE m1@@
Looking up cloudflared's latest release
Downloading https://github.com/cloudflare/cloudflared/releases/download/2025.8.1/cloudflared-linux-amd64
Checksum verified: sha256 2bd6bd8e40bd8e1aa3e9fe2cf1e1e8ddcb1a7e1c3ef0b65d4b2c7d6b0e2a9f11
cloudflared version 2025.8.1 (built 2025-08-21-1504 UTC)
@@SHARE-RUN m1@@
2025-08-25T03:14:07Z INF Thank you for trying Cloudflare Tunnel. Doing so, without a Cloudflare account, is a quick way to experiment and try it out. However, be aware that these account-less Tunnels have no uptime guarantee, are subject to the Cloudflare Online Services Terms of Use (https://www.cloudflare.com/website-terms/), and Cloudflare reserves the right to investigate your use of Tunnels for violations of such terms. If you intend to use Tunnels in production you should use a pre-created named tunnel by following: https://developers.cloudflare.com/cloudflare-one/connections/connect-apps
2025-08-25T03:14:07Z INF Requesting new quick Tunnel on trycloudflare.com...
2025-08-25T03:14:08Z ERR Error unmarshaling QuickTunnel response: error="failed to request quick Tunnel: Post \"https://api.trycloudflare.com/tunnel\": context deadline exceeded"
2025-08-25T03:14:09Z INF +--------------------------------------------------------------------------------------------+
2025-08-25T03:14:09Z INF |  Your quick Tunnel has been created! Visit it at (it may take some time to be reachable):  |
2025-08-25T03:14:09Z INF |  https://seasonal-deck-organisms-sf.trycloudflare.com                                      |
2025-08-25T03:14:09Z INF +--------------------------------------------------------------------------------------------+
2025-08-25T03:14:09Z INF Cannot determine default configuration path. No file [config.yml config.yaml] in [~/.cloudflared ~/.cloudflare-warp ~/cloudflare-warp /etc/cloudflared /usr/local/etc/cloudflared]
2025-08-25T03:14:09Z INF Version 2025.8.1 (Checksum 2bd6bd8e40bd8e1aa3e9fe2cf1e1e8ddcb1a7e1c3ef0b65d4b2c7d6b0e2a9f11)
2025-08-25T03:14:10Z INF Registered tunnel connection connIndex=0 connection=3e1c6f2a event=0 ip=198.41.200.13 location=sin07 protocol=quic
`

// The address is the quick tunnel's of this run, not one of a run before,
// nor the API cloudflared asks.
func TestParseShare(t *testing.T) {
	st := ParseShare(cloudflaredLog, "m1")
	if !st.Running || st.URL != "https://seasonal-deck-organisms-sf.trycloudflare.com" || st.Err != "" {
		t.Errorf("parsed %+v", st)
	}
	if st := ParseShare(cloudflaredLog, "m2"); st.Running || st.URL != "" {
		t.Errorf("a run that hasn't written yet: %+v", st)
	}
	starting := cloudflaredLog[:strings.Index(cloudflaredLog, "2025-08-25T03:14:09Z")]
	if st := ParseShare(starting, "m1"); !st.Running || st.URL != "" {
		t.Errorf("before the address: %+v", st)
	}
	failed := "@@SHARE m3@@\nLooking up cloudflared's latest release\nERROR: GitHub gives no sha256 for cloudflared-linux-amd64: not running it unverified\n"
	if st := ParseShare(failed, "m3"); st.Err != "GitHub gives no sha256 for cloudflared-linux-amd64: not running it unverified" || st.Running {
		t.Errorf("failed: %+v", st)
	}
}

// Waiting gives cloudflared shareTimeout to print its address once it
// runs, and stops at the script's error.
func TestWaitShare(t *testing.T) {
	oldPoll, oldTimeout := sharePoll, shareTimeout
	sharePoll, shareTimeout = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { sharePoll, shareTimeout = oldPoll, oldTimeout })
	ctx := context.Background()
	calls := 0
	url, err := waitShare(ctx, func(context.Context) (string, error) {
		calls++
		if calls < 3 {
			return "@@SHARE m1@@\n", nil
		}
		return cloudflaredLog, nil
	}, "m1")
	if err != nil || url != "https://seasonal-deck-organisms-sf.trycloudflare.com" {
		t.Errorf("url %q, %v", url, err)
	}
	_, err = waitShare(ctx, func(context.Context) (string, error) {
		return "@@SHARE m1@@\n@@SHARE-RUN m1@@\n2025-08-25T03:14:07Z INF Requesting new quick Tunnel on trycloudflare.com...\n", nil
	}, "m1")
	if err == nil || err.Error() != i18n.T("share.api_unconfirmed") {
		t.Errorf("no address: %v", err)
	}
	_, err = waitShare(ctx, func(context.Context) (string, error) {
		return "@@SHARE m1@@\nERROR: checksum mismatch\n", nil
	}, "m1")
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("script error: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := waitShare(cctx, func(context.Context) (string, error) { return "", context.Canceled }, "m1"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func TestShareStartupStages(t *testing.T) {
	const start = "@@SHARE run@@\n"
	const download = start + "@@SHARE-DOWNLOAD run@@\n"
	const run = download + "@@SHARE-RUN run@@\n"
	const address = "https://assigned.trycloudflare.com"
	const announcement = "2025-08-25T03:14:09Z INF |  " + address + "   |\n"
	for _, tc := range []struct {
		name, log, stage, url, detail string
	}{
		{"before launch", start + "ERROR: bad port", "share.process_unconfirmed", "", "bad port"},
		{"download", download + "ERROR: checksum mismatch", "share.download_unconfirmed", "", "checksum mismatch"},
		{"exec", run + "@@SHARE-EXIT run 127@@", "share.api_not_seen", "", "127"},
		{"quick tunnel API", run + "time ERR https://api.trycloudflare.com/tunnel: timeout\n@@SHARE-EXIT run 1@@", "share.api_unconfirmed", "", "timeout"},
		{"edge connection", run + announcement + "time ERR Failed to dial a quic connection\n@@SHARE-EXIT run 1@@", "share.edge_unconfirmed", address, "quic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, err := waitShare(context.Background(), func(context.Context) (string, error) { return tc.log, nil }, "run")
			if url != tc.url || err == nil || !strings.Contains(err.Error(), i18n.T(tc.stage)) || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("got URL %q and error %v", url, err)
			}
		})
	}
}

func TestOpenShareKeepsAddressWhenRegistrationIsUnconfirmed(t *testing.T) {
	oldConnect := shareConnect
	shareConnect = 5 * time.Millisecond
	t.Cleanup(func() { shareConnect = oldConnect })
	const address = "https://assigned.trycloudflare.com"
	sh := &shareLaunchTransport{t: t, address: address}
	url, err := OpenShare(context.Background(), sh, 8188)
	if url != address || err == nil || !strings.Contains(err.Error(), i18n.T("share.edge_unconfirmed")) {
		t.Fatalf("got URL %q and error %v", url, err)
	}
}

type shareLaunchTransport struct {
	t             *testing.T
	address, mark string
}

func (t *shareLaunchTransport) Upload(_ context.Context, path string, script []byte) error {
	if path != PluginDir(ShareID(8188))+"/run.sh" || !strings.Contains(string(script), `--url "http://127.0.0.1:$S_PORT"`) {
		t.t.Fatalf("unexpected upload to %q", path)
	}
	line := strings.SplitN(string(script), "\n", 3)[1]
	t.mark = strings.TrimPrefix(strings.TrimSuffix(line, "'"), "S_MARK='")
	return nil
}

func (t *shareLaunchTransport) Run(_ context.Context, cmd string) (string, int, error) {
	switch {
	case strings.Contains(cmd, "'prepare' 'share-8188'"), strings.Contains(cmd, "run share-8188"):
		return "", 0, nil
	case strings.Contains(cmd, "logs share-8188 200"):
		return "@@SHARE " + t.mark + "@@\n@@SHARE-RUN " + t.mark + "@@\n2025-08-25T03:14:09Z INF |  " + t.address + "  |\ntime ERR Failed to connect to edge\n", 0, nil
	default:
		t.t.Fatalf("unexpected command %q", cmd)
		return "", 1, nil
	}
}

func (*shareLaunchTransport) Close() error          { return nil }
func (*shareLaunchTransport) Done() <-chan struct{} { return nil }

func TestShareURLMustComeFromAddressAnnouncement(t *testing.T) {
	for _, raw := range []string{
		"http://good.trycloudflare.com", "https://api.trycloudflare.com", "https://good.trycloudflare.com.evil.example",
		"https://good.trycloudflare.com@evil.example", "https://good.trycloudflare.com:443",
		"https://good.trycloudflare.com/x", "https://good.trycloudflare.com?key=test", "https://good.trycloudflare.com#fragment",
		"https://a.b.trycloudflare.com", "https://-bad.trycloudflare.com", "https://good.trycloudflare.com\n",
	} {
		if ValidShareURL(raw) {
			t.Errorf("accepted %q", raw)
		}
		log := "@@SHARE run@@\n@@SHARE-RUN run@@\n2025-08-25T03:14:09Z INF |  " + raw + "   |\n"
		if st := ParseShare(log, "run"); st.URL != "" {
			t.Errorf("extracted %q from %q", st.URL, raw)
		}
	}
	if !ValidShareURL("https://assigned.trycloudflare.com") {
		t.Fatal("rejected a valid quick tunnel origin")
	}
	log := "@@SHARE run@@\n@@SHARE-RUN run@@\ntime ERR failed at https://not-assigned.trycloudflare.com\n"
	if st := ParseShare(log, "run"); st.URL != "" {
		t.Fatalf("accepted URL from an error: %+v", st)
	}
}

// The script gets its port and mark as plain shell assignments, with
// Unix line ends.
func TestShareScript(t *testing.T) {
	s := ShareScript(8188, "abc")
	if !strings.HasPrefix(s, "S_PORT=8188\nS_MARK='abc'\n") || strings.Contains(s, "\r") {
		t.Errorf("script starts %q", s[:40])
	}
	if !strings.Contains(s, "--no-autoupdate --url \"http://127.0.0.1:$S_PORT\"") || !strings.Contains(s, "digest") {
		t.Error("the script doesn't run the tunnel as expected, or doesn't check the digest")
	}
	if ShareID(8188) != "share-8188" {
		t.Error(ShareID(8188))
	}
}
