package plugins

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"colaunch/internal/agent"
	"colaunch/internal/hf"
)

//go:embed cache.sh
var cacheScript string

// agent.run stops the previous owner of an ID. Give each fetch its own
// private files, monitor and completion marker, even across reconnects.
func deployBuiltin(ctx context.Context, env *Env, id, prefix string, vars map[string]string, script, check string) error {
	endpoint := vars["HF_ENDPOINT"]
	vars["DOWNLOAD_ONLY"] = "0"
	if env.Settings["download_only"] == "1" {
		var nonce [12]byte
		rand.Read(nonce[:])
		id = fmt.Sprintf("model-fetch-%x", nonce)
		vars = map[string]string{
			"DOWNLOAD_ONLY": "1", "DOWNLOADS": vars["DOWNLOADS"],
			"REPO": vars["REPO"],
		}
		check = "test -f " + agent.PluginDir(id) + "/complete"
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := agent.StopPlugin(cleanup, env.Shell, id); err != nil {
				env.Log("%s: %v", id, err)
			}
		}()
	}
	vars["HF_TOKEN_FILE"] = ""
	if token := hf.TokenFor(endpoint, env.HFToken); token != "" {
		file, err := agent.PutPrivate(ctx, env.Shell, id, "hf-token", []byte(token))
		if err != nil {
			return err
		}
		vars["HF_TOKEN_FILE"] = file
	} else if env.HFToken != "" {
		env.Log("The Hugging Face token isn't sent to %s, which isn't huggingface.co.", endpoint)
	}
	vars["DRIVE_CACHE"] = "0"
	if env.Settings["drive_cache"] == "1" {
		vars["DRIVE_CACHE"] = "1"
	}
	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	for _, k := range sortedKeys(vars) {
		fmt.Fprintf(&b, "export %s_%s=%s\n", prefix, k, ShellQuote(vars[k]))
	}
	b.WriteString(cacheScript)
	b.WriteString(script)
	return deployScript(ctx, env, id, b.String(), check, 90*time.Minute)
}
