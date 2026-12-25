# How Colaunch works

## The parts

| Package | |
|---|---|
| `internal/google` | OAuth 2.0 for installed apps: PKCE, a loopback server on 127.0.0.1, pasting the address on phones; refreshing tokens; finding the Colab extension's client in editors |
| `internal/colab` | Colab's API: runtimes (`colaboratory.googleapis.com/v1beta/runtimes`), compute units (`colab.pa.googleapis.com/v1/user-info`), a runtime's resources; and runtime transport over `/colab/ssh` or `/colab/tty` |
| `internal/agent` | `agent.py`, which runs on the runtime, and the calls to it |
| `internal/tunnel` | Local TCP listeners on 127.0.0.1 with SSH channels, the terminal mux, or the HTTPS port proxy in `internal/core` |
| `internal/hf` | a Hugging Face repository's GGUF files, their quantizations, and which fits |
| `internal/plugins` | plugins: the llama one, and those of `plugin.json` |
| `internal/core` | accounts, sessions (a runtime and its plugin), the limits on cost; no interface |
| `internal/chat` | streaming chat with an OpenAI-compatible API |
| `internal/app` | the interface, MyGo's native UI |
| `internal/i18n` | the strings in English, Simplified and Traditional Chinese |

## Launching

1. The plugin checks its values (the llama plugin lists the repository's
   GGUF files) before anything costs money.
2. `CreateRuntime` asks Colab for the machine and waits for the operation.
3. Colaunch connects to the runtime, uploads `agent.py`, and asks
   it what the machine has. With a least GPU memory set, a runtime with
   less is given back and another asked for, up to the number of tries in
   the settings.
4. The watchdog's limits go to the runtime, and the watchdog starts.
5. The plugin deploys. The llama plugin picks the quantization now, for the
   memory the runtime has, and runs `llama.sh` there.
6. The plugin's ports are forwarded to 127.0.0.1.

If the plugin fails, the runtime is given back, unless the settings keep
failed runtimes.

## Runtime transport

Colaunch prefers Colab’s SSH-over-WebSocket endpoint at `/colab/ssh` on the
runtime proxy. The upgrade sends the proxy token, the `colab-cli` client agent
and `ssh-mode-proxy` query values, and an OpenSSH Ed25519 public key in
`X-Colab-Ssh-Pubkey`. Colaunch generates one key per app process and keeps
its private half in memory. The proxy’s TLS certificate authenticates
Colab. Colaunch trusts the SSH host key presented through that proxy on
first use and pins it in memory for the same runtime until the app exits.
The WebSocket carries SSH bytes. Colaunch writes binary frames and accepts
binary and text frames. [Official CLI SSH implementation](https://github.com/googlecolab/google-colab-cli/blob/7370b25f953a3f9a29f925a85607359f2f05d749/src/colab_cli/commands/ssh.py) · [SSH access and status codes](https://github.com/googlecolab/google-colab-cli/blob/7370b25f953a3f9a29f925a85607359f2f05d749/docs/06_ssh_access.md)

One SSH connection as `root` carries independent channels for commands,
stdin uploads, deployment monitoring and `direct-tcpip` to loopback ports.
Commands run without a PTY and return combined output and the exit status.
Uploads check their byte length before atomically renaming a private file
in the destination directory. SSH keepalives detect a dropped connection.
The next operation refreshes the proxy credentials and shares one replacement
connection. Local listeners keep their addresses and new requests redial
through it. A failed remote dial is reported in the session log. Forwarded
traffic updates the watchdog’s activity file. Colab’s SSH connection limit
depends on the plan, up to five. HTTP 429 surfaces the limit without opening
a terminal. [Official CLI SSH access](https://github.com/googlecolab/google-colab-cli/blob/7370b25f953a3f9a29f925a85607359f2f05d749/docs/06_ssh_access.md)

A live runtime ran commands over SSH but left `direct-tcpip` opens
unanswered. A forward therefore waits 8 seconds for the channel, without
closing the connection, and a late channel is closed. If the open stalls
or is refused as prohibited or unknown, the forward runs `python3 -u
agent.py relay PORT` on an exec channel without a PTY. The relay connects
to `127.0.0.1:PORT` and copies raw bytes between the socket and its
stdin and stdout. EOF in either direction becomes a half-close. Colaunch
treats the command's stdout as reads and its stdin as writes. A relay that
cannot connect exits non-zero, and its bounded stderr becomes the read
error. After the first relay works, the session uses relays for that
runtime and generation and logs the switch once. Each connection uses one
SSH channel. The terminal fallback is unchanged.

### HTTP ports

ComfyUI, web and OpenAI-compatible ports share a dedicated Jupyter kernel per
runtime. Colaunch uses the original authenticated runtime HTTPS address to
create a kernel and opens its `/channels` WebSocket. Google’s CLI uses this
endpoint family for Python execution. Colaunch creates a separate kernel for
forwarding and does not attach to an existing notebook kernel. The runtime
connector only dials loopback ports declared by the plugin.
[Google Colab CLI runtime client](https://github.com/googlecolab/google-colab-cli/blob/5448102/src/colab_cli/runtime.py)

Colaunch passes raw TCP data through Jupyter Comm messages, with per-stream
flow control and bounded buffers. This carries HTTP, WebSockets and streaming
responses. ComfyUI becomes available after a request to `/system_stats`
through the local listener returns a valid response. The app retains the
listener and checks it again when the relay disconnects. It refreshes the
same runtime's credentials once on authentication failure. Stopping or
closing the app cancels the relay and attempts to delete its dedicated kernel.
Actual forwarded traffic updates the watchdog activity file on the runtime.
TCP-only ports and user-configured TCP forwards use the transport above.

The earlier port-subdomain approach returned HTTP 404 on a live ComfyUI
runtime. The Jupyter relay is covered by local Jupyter Server and ipykernel
integration tests. Colab's kernel route, permissions and bandwidth limits for
this use still need live verification.

### Other transport details

An HTTP 404 or an explicitly unsupported upgrade selects the `/colab/tty`
fallback. Google describes the terminal as a tmux-wrapped bash and removed
its `/colab/tty` transport in favor of `colab ssh`. Multiple attachments can
share a pane, so replay or competing input can disrupt command markers and
foreground processes. Colaunch uses one terminal attachment at a time. The
fallback reads status snapshots or probes the control shell during deployment.
For forwarding it detaches the control shell before opening the agent mux,
and leaves the mux attached while it has clients. Shell-only operations may
need to wait for those clients to disconnect. On reattachment Colaunch asks
a surviving mux to quit before starting bash. The shared terminal can still
replay output or lose markers across a handoff. [Official CLI execution and interactive history](https://github.com/googlecolab/google-colab-cli/blob/7370b25f953a3f9a29f925a85607359f2f05d749/docs/02_execution_and_interactive.md)

The detached installer publishes readiness, liveness and a bounded log tail
through the runtime’s HTTPS Jupyter Contents API. Colaunch validates the
launch identifier and snapshot freshness. If snapshots fail, an SSH exec
channel streams `agent.py wait-ready` with the existing ready marker and
nonce, checksum and offset checks on each reply. The TTY fallback uses a
one-shot probe through its control shell. Log reads try the Contents API
under `/content/colaunch` and then `colaunch/` on HTTP 404, with shell reads
as a fallback. The installer and watchdog keep running during reconnects.

The local TLS wire test covers the SSH upgrade and channels. A second
in-memory SSH server leaves `direct-tcpip` unanswered and runs the real
`agent.py relay`. A user report from v0.1.16 shows that runtimes created
through `colaboratory.googleapis.com` expose `/colab/ssh` and run commands.
In that report, `direct-tcpip` opens did not complete. The terminal fallback
covers runtimes that report no SSH endpoint.

## The watchdog

`agent.py watchdog` runs detached on the runtime and reads
`/content/colaunch/watchdog.json` every 15 seconds:

- `stop_at`: the time the schedule stops the runtime;
- `budget_at`: when the spending cap or the balance floor would be passed
  at the account's rate, which the app updates while it runs;
- `idle_minutes`: how long without activity: traffic through the tunnel, a
  GPU over 10 % busy, or a plugin touching its busy file.

When one passes, it records why in `stopped.json` and asks Colab to
unassign the runtime, at `http://$TBE_RUNTIME_ADDR/unassign`, as
`google.colab.runtime.unassign()` does. With the app open, Colaunch also
checks the balance every minute and stops the runtime itself.

## Public links

With **Settings → Risky features → Public links** on, a port can be made
public: `agent.py run share-<port>` runs `share.sh` as a plugin, its pid
and log in the plugin's private folder. The script downloads cloudflared's
latest Linux amd64 release, checked against the asset's `digest` in
GitHub's API, and runs `cloudflared tunnel --no-autoupdate --url
http://127.0.0.1:<port>`. The app reads the
`https://….trycloudflare.com` address from the log. Links live only in
memory: stopping the session closes them, and reconnecting after a restart
closes any left running. After Colab obtains an address, the app checks it
through HTTPS independently of local port forwarding. For ComfyUI it checks
`/system_stats`. If the check fails, the app shows the failure and lets the
user check the same address again or close the link.

### Protected model APIs

`plugins.Port.APIBase` derives client URLs from each port's protocol and actual
origin. The in-app chat stays on the first declared OpenAI-compatible port.
Local HTTP checks gate the displayed address and the first ready notification.
An HTTP response confirms transport, including a server asking for authentication.
ComfyUI also requires valid system statistics.

The opt-in gateway has a separate lifetime from listeners on the user's device.
`core.StartModelAPI` resolves a declared HTTP port and creates an in-memory key.
`agent.OpenAPIGateway` delivers private configuration to `gateway.py`, which
removes the file, binds a fresh loopback port and reports it with a launch nonce.
The gateway authenticates each request, checks its route and rebuilds headers
for a fixed local destination. Only an explicitly bound source key can reach it.
The user must confirm a second action to connect `cloudflared` to this listener.
The unauthenticated Quick Tunnel probe expects the gateway's 401 challenge
and marker. A client can verify the backend with a separate authenticated call.

Quick and named tunnels share the publication policy. A direct link and a
protected gateway for its source are mutually exclusive. Shutdown closes the
tunnels before releasing the gateway listener. Reattachment checks for stale
processes and blocks new sharing if cleanup cannot be confirmed. See the
[API guide](model-api.md#english) for client protocols and limits.

### Images and usage

The ComfyUI gateway also accepts `GET /v1/models` and `POST /v1/images/generations`.
At startup Go serializes API graphs from the same `comfy.Family.Workflow`
builders used by Create. The runtime reads the local deployment metadata,
fills marked graph inputs, submits the prompt and polls that job's history.
It reads PNG output from the designated SaveImage node over loopback. The
client receives Base64 in JSON. The user-facing [API guide](model-api.md)
describes supported fields and limits.

After route and framing checks, the gateway admits an authenticated request
under one lock. Each credential has a cumulative request count, an active
count and payload byte counters. Health probes bypass admission. A private
agent command delivers sealed key operations by atomic rename, authenticates
against the original gateway credential and returns only numeric snapshots.
No key management route is exposed over HTTP. Closing the gateway drops all
counters and credentials.

### Managing models

`Manager.ManageModel` owns one operation per existing session and checks its
runtime generation. Download-only jobs have independent process IDs and
completion markers. Switching stages the download before restarting the same
engine, pins the chosen quantization and attempts one rollback on failure.
An unconfirmed restart is persisted so the app can withhold stale model
endpoints after a disconnect. The session's original budget and watchdog
continue throughout.

`models.py` scans the two managed GGUF locations. Deletion uses an opaque
snapshot ID, a fresh scan, the shared installer lock and file identity checks.
`cache.sh` verifies temporary downloads before replacement. See the
[cache guide](models.md#english) for dependency invalidation and optional Drive
storage.

## State

`settings.json` and `state.json` (accounts, and sessions with their
runtimes, to reconnect to after a restart) are in the app's data folder.
Refresh tokens and the Hugging Face token are in the system's keychain, or
in `secrets.json`, readable by the user alone, where there is none.
