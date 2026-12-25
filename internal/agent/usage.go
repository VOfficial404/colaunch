package agent

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"colaunch/internal/colab"
	"colaunch/internal/i18n"
)

//go:embed usage_control.py
var usageControl string

const MaxGatewayRequests = 1<<31 - 1
const MaxGatewayConnections = 32

type GatewayUsage struct {
	ID, Limit, Concurrent      int
	Requests, Active, Up, Down uint64
}

type GatewayChange struct {
	Op         string `json:"op"`
	ID         int    `json:"id"`
	Limit      int    `json:"limit"`
	Concurrent int    `json:"concurrent"`
	Key        string `json:"-"`
}

func (c GatewayChange) Valid() bool {
	if c.ID < 0 || c.ID > MaxGatewayRequests || c.Limit < 0 || c.Limit > MaxGatewayRequests || c.Concurrent < 0 || c.Concurrent > MaxGatewayConnections {
		return false
	}
	switch c.Op {
	case "list", "set":
		return c.Key == ""
	case "add":
		return c.ID > 0 && len(c.Key) == 43 && gatewayToken(c.Key)
	case "revoke":
		return c.ID > 0 && c.Key == ""
	}
	return false
}

// ManageGateway binds the command to this launch via its original credential.
// Neither shell arguments nor the response contain a bearer token.
func ManageGateway(ctx context.Context, sh colab.Transport, source, remote int, master string, change GatewayChange) ([]GatewayUsage, error) {
	failed := errors.New(i18n.T("usage.failed"))
	if !gatewayPort(source) || !gatewayPort(remote) || source == remote || master == "" || !gatewayToken(master) || !change.Valid() {
		return nil, failed
	}
	data, err := json.Marshal(struct {
		GatewayChange
		Master string `json:"master"`
		Secret string `json:"key"`
	}{change, master, change.Key})
	if err != nil {
		return nil, failed
	}
	file, err := PutPrivate(ctx, sh, GatewayPrefix+strconv.Itoa(source), "usage.json", data)
	if err != nil {
		return nil, failed
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	mark := hex.EncodeToString(nonce[:])
	// Keep the command on one line for the terminal transport.
	cmd := "python3 -I -c " + shellQuote("exec("+strconv.Quote(usageControl)+")") + " " + shellQuote(file) + " " + strconv.Itoa(remote) + " " + mark
	out, code, err := sh.Run(ctx, cmd)
	text, ok := strings.CutPrefix(lastLine(out), mark+" ")
	var rows []GatewayUsage
	if err != nil || code != 0 || !ok || json.Unmarshal([]byte(text), &rows) != nil || len(rows) == 0 || rows[0].ID != 0 {
		return nil, failed
	}
	seen := make(map[int]bool)
	for _, r := range rows {
		if seen[r.ID] || !(GatewayChange{Op: "set", ID: r.ID, Limit: r.Limit, Concurrent: r.Concurrent}).Valid() || r.Active > MaxGatewayConnections || r.Active > r.Requests {
			return nil, failed
		}
		seen[r.ID] = true
	}
	if change.Op != "list" && seen[change.ID] == (change.Op == "revoke") {
		return nil, failed
	}
	return rows, nil
}
