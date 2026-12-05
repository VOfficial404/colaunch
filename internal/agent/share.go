package agent

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

// shareScript runs cloudflared's quick tunnel to a port of the runtime,
// downloading cloudflared, checked against its sha256, the first time.
//
//go:embed share.sh
var shareScript string

// cloudflaredScript has the functions that fetch cloudflared, checked
// against its sha256, which share.sh and domain.sh call.
//
//go:embed cloudflared.sh
var cloudflaredScript string

// SharePrefix starts the IDs of the plugins that run public links.
const SharePrefix = "share-"

// ShareID is the plugin that runs the public link to a port: its pid and
// log are in its folder, which only its owner opens.
func ShareID(port int) string { return fmt.Sprintf("%s%d", SharePrefix, port) }

// Bound each stage independently. After an address is printed, allow a
// short registration window before handing the address to the app anyway.
var (
	shareStart    = 20 * time.Second
	shareDownload = 5 * time.Minute
	shareTimeout  = 60 * time.Second
	shareConnect  = 12 * time.Second
	sharePoll     = 2 * time.Second
)

const shareCommandTimeout = 30 * time.Second

// ShareScript is the script that runs the public link to port, which
// marks its lines in the log with mark.
func ShareScript(port int, mark string) string {
	return fmt.Sprintf("S_PORT=%d\nS_MARK=%s\n", port, shellQuote(mark)) + unix(cloudflaredScript) + unix(shareScript)
}

// unix gives a script Unix line ends, as bash wants.
func unix(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

var (
	quickURL     = regexp.MustCompile(`^https://([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)\.trycloudflare\.com$`)
	quickAddress = regexp.MustCompile(`\bINF\s+\|\s+(https://\S+)\s+\|$`)
	errLine      = regexp.MustCompile(`(?m)^ERROR: (.*)$`)
)

// ValidShareURL accepts only the canonical origin printed by a quick tunnel.
func ValidShareURL(raw string) bool {
	match := quickURL.FindStringSubmatch(raw)
	return match != nil && match[1] != "api"
}

// ShareState describes the startup milestones recorded by this run.
type ShareState struct {
	Started, Preparing, Running, Requested, Connected bool
	URL, Err, Exit, Detail                            string
}

// ParseShare reads only the marked run and accepts the address only from
// cloudflared's announcement, never from an error's URL.
func ParseShare(log, mark string) ShareState {
	start := "@@SHARE " + mark + "@@"
	download := "@@SHARE-DOWNLOAD " + mark + "@@"
	run := "@@SHARE-RUN " + mark + "@@"
	exit := "@@SHARE-EXIT " + mark + " "
	var st ShareState
	for line := range strings.Lines(log) {
		line = strings.TrimSpace(line)
		switch {
		case line == start:
			st = ShareState{Started: true}
		case strings.HasPrefix(line, "@@SHARE "):
			st = ShareState{}
		case !st.Started:
		case line == download:
			st.Preparing = true
		case strings.HasPrefix(line, "ERROR: "):
			st.Err = strings.TrimSpace(strings.TrimPrefix(line, "ERROR: "))
		case line == run:
			st.Running = true
		case !st.Running:
		case strings.HasPrefix(line, exit) && strings.HasSuffix(line, "@@"):
			st.Exit = strings.TrimSuffix(strings.TrimPrefix(line, exit), "@@")
		case strings.Contains(line, " INF Requesting new quick Tunnel "):
			st.Requested = true
		case strings.Contains(line, " INF Registered tunnel connection "):
			st.Connected = true
		case strings.Contains(line, " ERR ") || strings.Contains(line, " FTL "):
			st.Requested = st.Requested || strings.Contains(line, "https://api.trycloudflare.com/")
			st.Detail = line
		case st.URL == "":
			if m := quickAddress.FindStringSubmatch(line); m != nil && ValidShareURL(m[1]) {
				st.URL, st.Detail = m[1], ""
			}
		}
	}
	return st
}

// OpenShare launches cloudflared on the runtime. An assigned URL may be
// returned alongside a connection error. The caller owns remote cleanup.
func OpenShare(ctx context.Context, sh colab.Transport, port int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	b := make([]byte, 8)
	rand.Read(b)
	mark := hex.EncodeToString(b)
	id := ShareID(port)
	// A cancel from the UI must not race the detached launch with a stop.
	// Let the bounded launch finish first, then the caller can close it.
	launch, cancel := context.WithTimeout(context.WithoutCancel(ctx), shareCommandTimeout)
	err := RunPlugin(launch, sh, id, ShareScript(port, mark))
	cancel()
	if err != nil {
		return "", errors.New(i18n.F("share.launch_failed", err))
	}
	return waitShare(ctx, func(ctx context.Context) (string, error) {
		out, code, err := sh.Run(ctx, fmt.Sprintf("python3 %s logs %s 200", Path, id))
		if err == nil && code != 0 {
			err = shareDetail(i18n.F("share.log_status", code), out)
		}
		return out, err
	}, mark)
}

func sharePhase(st ShareState) (key string, timeout time.Duration) {
	switch {
	case st.URL != "":
		return "share.edge_unconfirmed", shareConnect
	case st.Requested:
		return "share.api_unconfirmed", shareTimeout
	case st.Running:
		return "share.api_not_seen", shareTimeout
	case st.Preparing:
		return "share.download_unconfirmed", shareDownload
	default:
		return "share.process_unconfirmed", shareStart
	}
}

func waitShare(ctx context.Context, logs func(context.Context) (string, error), mark string) (string, error) {
	key, timeout := sharePhase(ShareState{})
	deadline := time.Now().Add(timeout)
	var st ShareState
	var logErr error
	for time.Now().Before(deadline) {
		read, cancel := context.WithTimeout(ctx, min(time.Until(deadline), 8*time.Second))
		out, err := logs(read)
		cancel()
		logErr = err
		if ctx.Err() != nil {
			return st.URL, ctx.Err()
		}
		if err == nil {
			if next := ParseShare(out, mark); next.Started {
				st = next
			}
			if next, timeout := sharePhase(st); next != key {
				key, deadline = next, time.Now().Add(timeout)
			}
		}
		message := i18n.T(key)
		switch {
		case st.Err != "":
			return st.URL, shareDetail(message, st.Err)
		case st.Exit != "":
			message += " " + i18n.F("share.process_exit", st.Exit)
			return st.URL, shareDetail(message, st.Detail)
		case st.Connected && st.URL != "":
			return st.URL, nil
		}
		select {
		case <-ctx.Done():
			return st.URL, ctx.Err()
		case <-time.After(min(time.Until(deadline), sharePoll)):
		}
	}
	if ctx.Err() != nil {
		return st.URL, ctx.Err()
	}
	message := i18n.T(key)
	if logErr != nil {
		message += " " + i18n.F("share.logs_unavailable", logErr)
	}
	return st.URL, shareDetail(message, st.Detail)
}

func shareDetail(message, detail string) error {
	if detail != "" {
		// Keep only a bounded line of diagnostic output for the toast and log.
		detail = strings.Join(strings.Fields(detail), " ")
		if chars := []rune(detail); len(chars) > 320 {
			detail = string(chars[:320]) + "…"
		}
		message += " " + detail
	}
	return errors.New(message)
}

// ProbeShareOrigin observes the runtime loopback service without sending
// credentials or following redirects. It is only a diagnostic for a failed
// public check. Any HTTP status shows that an HTTP server answered.
func ProbeShareOrigin(ctx context.Context, sh colab.Transport, port int, path string) (int, error) {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#") {
		return 0, errors.New(i18n.T("share.invalid_probe_path"))
	}
	target := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	cmd := "curl -q --noproxy '*' --globoff --silent --max-time 5 --output /dev/null --write-out '%{http_code}' -- " + shellQuote(target)
	out, code, err := sh.Run(ctx, cmd)
	if err != nil {
		return 0, err
	}
	if status, err := strconv.Atoi(lastLine(out)); err == nil && status >= 100 && status <= 599 {
		return status, nil
	}
	return 0, errors.New(i18n.F("share.origin_curl", code))
}

// StopShare closes the public link to port.
func StopShare(ctx context.Context, sh colab.Transport, port int) error {
	out, code, err := sh.Run(ctx, fmt.Sprintf("python3 %s stop %s", Path, ShareID(port)))
	if err != nil {
		return err
	}
	if code != 0 || strings.Contains(out, "left running") {
		return shareDetail(i18n.F("share.stop_status", code), out)
	}
	return nil
}
