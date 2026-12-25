package agent

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

// GatewayPrefix reserves one runtime plugin per source port.
const GatewayPrefix = "gw-"

//go:embed gateway.py
var gatewayScript string

//go:embed usage.py
var usageScript string

func gatewayPort(port int) bool { return port > 0 && port <= 65535 && port != 8080 }

func gatewayToken(s string) bool {
	return len(s) <= 4096 && strings.IndexFunc(s, func(r rune) bool { return r < 33 || r > 126 || r == ',' }) < 0
}

// ValidGatewayBase is shared by manifest validation and gateway startup.
func ValidGatewayBase(kind, path string) bool {
	if path == "" {
		return true
	}
	if kind != "api" || !strings.HasPrefix(path, "/") || strings.Contains(path, "//") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		s, err := url.PathUnescape(part)
		if err != nil || !utf8.ValidString(s) || s == "." || s == ".." || strings.ContainsAny(s, "/\\%?#;") ||
			strings.ContainsFunc(s, unicode.IsControl) || strings.ContainsFunc(s, unicode.IsSpace) {
			return false
		}
	}
	return true
}

// OpenAPIGateway starts an authenticated listener on a new loopback port.
// The caller supplies a fresh random key and serializes operations per source.
func OpenAPIGateway(ctx context.Context, sh colab.Transport, source int, kind, key, upstreamKey, basePath string) (int, error) {
	if !ValidGatewayBase(kind, basePath) || !gatewayPort(source) || key == "" || key == upstreamKey || !gatewayToken(key) || !gatewayToken(upstreamKey) {
		return 0, errors.New(i18n.T("agent.gw_invalid"))
	}
	switch kind {
	case "openai", "comfyui", "web", "api":
	default:
		return 0, errors.New(i18n.T("agent.gw_invalid"))
	}
	id := GatewayPrefix + strconv.Itoa(source)
	var nonce [16]byte
	rand.Read(nonce[:])
	mark := hex.EncodeToString(nonce[:])
	data, err := json.Marshal(map[string]any{"source": source, "kind": kind, "basePath": basePath, "key": key, "upstream": upstreamKey, "nonce": mark})
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ready := false
	defer func() {
		if !ready {
			cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			_ = StopAPIGateway(cleanup, sh, source)
		}
	}()
	// Never propagate upload diagnostics, which could contain private data.
	file, err := PutPrivate(ctx, sh, id, "gateway.json", data)
	if err == nil {
		script := "exec python3 -I -u - " + shellQuote(file) + " <<'PY'\n" + usageScript + "\n" + imagesGatewayScript + "\n" + gatewayScript + "\nPY\n"
		err = RunPlugin(ctx, sh, id, script)
	}
	if err != nil {
		return 0, errors.New(i18n.T("agent.gw_start"))
	}
	wait, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	for {
		log, err := Logs(wait, sh, id, 8)
		if err == nil && wait.Err() == nil {
			for _, line := range strings.Split(unix(log), "\n") {
				if text, ok := strings.CutPrefix(line, "GATEWAY "+mark+" "); ok {
					port, err := strconv.Atoi(text)
					if err == nil && strconv.Itoa(port) == text && gatewayPort(port) && port != source {
						ready = true
						return port, nil
					}
				}
			}
		}
		select {
		case <-wait.Done():
			return 0, errors.New(i18n.T("agent.gw_start"))
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// StopAPIGateway also removes any private files left by an interrupted launch.
func StopAPIGateway(ctx context.Context, sh colab.Transport, source int) error {
	if !gatewayPort(source) {
		return errors.New(i18n.T("agent.gw_invalid"))
	}
	out, code, err := sh.Run(ctx, "python3 "+Path+" stop "+GatewayPrefix+strconv.Itoa(source))
	if err != nil || code != 0 || strings.Contains(out, "left running") || lastLine(out) != "stopped" {
		return errors.New(i18n.T("agent.gw_stop"))
	}
	return nil
}
