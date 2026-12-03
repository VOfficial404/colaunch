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

ComfyUI, web and OpenAI-compatible ports go through Colab's runtime proxy
over HTTPS first, without SSH or `/colab/tty`. The first DNS label of the
proxy's host starts with a port, as in `https://8080-m-s-foo.bar.prod.colab.dev`
in the [VS Code extension's tests](https://github.com/googlecolab/colab-vscode/blob/main/src/colab/client/v1/index.unit.test.ts).
`colab.PortURL` replaces that prefix with the forwarded port. It accepts
only HTTPS hosts whose first label matches `^\d{1,5}-` and does not guess
other forms. A user report from v0.1.17 showed why: ComfyUI was serving,
but every new SSH channel stalled, including the relay's exec channel.

The local listener is unchanged. Each accepted connection is served by
`httputil.ReverseProxy` in the app. Requests get the proxy token and the
client agent, `Host` becomes the upstream host, and the client's `X-Colab-*`
headers, cookies and `X-Forwarded-*` are removed. `Authorization` passes,
because OpenAI clients send their API key there. A same-origin `Origin` is
dropped so ComfyUI does not compare it with the proxy's host. WebSocket
upgrades pass through, and responses stream without buffering. Responses
lose `Set-Cookie` and `X-Colab-*`. A redirect to the upstream host points
back at the local listener. Redirects are not followed. The transport
reuses the TLS and proxy settings of the app's HTTP client over HTTP/1.1.
It has no overall timeout and waits 60 seconds for response headers, or 10
minutes for OpenAI-compatible ports. Completions without streaming send
their headers only at the end.

A 401 or 403 fetches new credentials for the same runtime, stores them for
the session and sends the request once more. Only requests without a body
are sent again. Credentials that expire within a minute are refreshed first.

Not verified on a live runtime: whether the proxy token is accepted for
ports other than 8080. So each HTTP port is checked through its local
listener when it opens. ComfyUI uses its `/system_stats` check. Web and API
ports get a `GET` of their path, which passes below status 400. A failure
falls back to the SSH or terminal forward above. Failures include DNS, TLS,
timeouts, 401, 403, 404, 5xx, or an address without a port prefix. The log
gives the route and the reason. The session keeps the result per port
until the runtime or generation changes. **Retry** probes HTTPS again.
TCP ports, including the ones a user adds, keep the SSH path. Public links,
custom domains and Create use the same 127.0.0.1 address.

Traffic through the HTTPS proxy touches the watchdog's activity file over
an SSH connection that is already open, at most every 10 seconds. It never
opens one. Without one, the idle limit counts GPU use and the plugin's busy
file instead.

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
closes any left running.

## State

`settings.json` and `state.json` (accounts, and sessions with their
runtimes, to reconnect to after a restart) are in the app's data folder.
Refresh tokens and the Hugging Face token are in the system's keychain, or
in `secrets.json`, readable by the user alone, where there is none.
