package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"colaunch/internal/colab"
)

//go:embed models.py
var modelScript []byte

// CachedWeights describes one model, including all shards. No remote path is
// ever accepted back from the UI. ID changes when the files change.
type CachedWeights struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Parts     int    `json:"parts"`
}

type ModelInventory struct {
	Models    []CachedWeights `json:"models"`
	Truncated bool            `json:"truncated"`
}

var weightID = regexp.MustCompile(`^[0-9a-f]{64}$`)
var weightName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,254}$`)

// InspectModels also works on runtimes created before this command existed.
// The optional deletion uses a fresh inventory on the machine itself.
func InspectModels(ctx context.Context, sh colab.Transport, plugin, removeID string) (ModelInventory, error) {
	var inv ModelInventory
	failed := errors.New("could not verify the model cache")
	if plugin != "llama" && plugin != "comfyui" || removeID != "" && !weightID.MatchString(removeID) {
		return inv, failed
	}
	const file = Home + "/models.py"
	if err := sh.Upload(ctx, file, modelScript); err != nil {
		return inv, failed
	}
	out, code, err := sh.Run(ctx, "python3 -I "+file+" "+plugin+" "+shellQuote(removeID))
	if code != 0 || err != nil || len(out) > 512<<10 || json.Unmarshal([]byte(lastLine(out)), &inv) != nil || inv.Models == nil || len(inv.Models) > 256 {
		return ModelInventory{}, failed
	}
	seen := make(map[string]bool)
	for _, row := range inv.Models {
		if !weightID.MatchString(row.ID) || seen[row.ID] || row.ID == removeID || !weightName.MatchString(row.Directory) || !weightName.MatchString(row.Name) ||
			!strings.HasSuffix(strings.ToLower(row.Name), ".gguf") || row.Size <= 0 || row.Size > 1<<52 || row.Parts < 1 || row.Parts > 4096 {
			return ModelInventory{}, failed
		}
		seen[row.ID] = true
	}
	return inv, nil
}
