# Changelog

The release workflow takes a version's notes from its section here.

## [0.1.21]

- Call `GET /v1/models` and `POST /v1/images/generations` through the protected ComfyUI gateway for Qwen-Image, FLUX.1 and Z-Image. Receive PNGs as `b64_json`. Native image and video workflows remain available.
- Add, limit and revoke gateway keys from **API / reverse proxy**. Each key has independent request and concurrency limits, active requests and byte counters. The runtime enforces them while the desktop is offline.
- Open **Models** to check GPU use, download weights without restarting the service, remove unused GGUF files or switch models on the same runtime. Colaunch stages the download first and attempts to restore the previous model if startup fails.
- Reuse compatible ComfyUI installations and llama.cpp builds, verify cached downloads and resume interrupted transfers. Optional caching on an already mounted Google Drive is off by default. Custom CUDA packages now need a published checksum or Colaunch tries a source build.

## [0.1.20]

- Open **API / reverse proxy** on a runtime or port to copy the correct local endpoint or enable a protected, per-port gateway on the runtime. Publish separately through a Quick Tunnel or a named Cloudflare Tunnel. The gateway also works when the local relay is down.
- Use OpenAI-compatible clients with llama.cpp or Ollama, native ComfyUI workflows with image and video models, or declare a custom `api` base path. Keep upstream credentials separate from the gateway key. Quick Tunnels require non-streaming requests for APIs that use SSE.
- Wait for an actual HTTP response before offering a local model endpoint. Report failed probes and allow retries without switching an ongoing chat to another port.
- Keep track of runtimes when a deletion fails or the owner signs out. Stop requesting replacement GPUs until release is confirmed. Check the balance before starting a deployment with a spending cap.
- Protect password fields when task definitions disappear. Retry remote notification changes after disconnections and validate manually installed tasks using the same rules as imports.

## [0.1.19]

- Forward ComfyUI, web and OpenAI-compatible ports through a dedicated Jupyter kernel at the original Colab runtime address. Verify ComfyUI through the local port before making it available.
- Check Cloudflare quick links independently of local port forwarding. Show startup and reachability errors, and recheck the same address from Runtimes or Ports.

## [0.1.18]

- Forward ComfyUI, web and OpenAI-compatible ports through Colab's HTTPS runtime proxy instead of SSH channels. WebSockets, streamed responses and API keys pass through. If the proxy fails a port's first check, Colaunch uses SSH forwarding for that port and logs why. This fixes ComfyUI starting but its local address timing out when Colab's SSH channels stall.

## [0.1.17]

- Forward ports through the SSH command channel when Colab leaves direct port forwarding unanswered for 8 seconds or refuses it. `agent.py relay` carries each connection on the runtime, and the session keeps using it for that runtime. This fixes ComfyUI starting but its local address failing with “context deadline exceeded”.

## [0.1.16]

- Use Colab SSH for commands, uploads, deployment monitoring, and local port forwarding. Local listeners reconnect on new requests if SSH drops.
- Use the Colab terminal on runtimes without SSH. Verify the local ComfyUI endpoint before showing it as ready, and show connection errors with a retry action.
- Select, preview, replace, and remove an input image in Create. Use denoise strength for image-to-image, or use the image as the first frame with Wan 2.2 5B.

## [0.1.15]

- Continue monitoring a deployment through the runtime file API when terminal connections fail. The installer and its status writer stay on the assigned GPU. Colaunch checks both Contents paths for files under `/content`.
- Preserve curl errors in the ComfyUI download log so that a failed transfer shows its cause.

## [0.1.14]

- Preserve diagnostics from both the deployment monitor and the control terminal when neither can report a plugin’s status.
- Try to recover the installer’s log through the runtime’s file API if terminal connections fail, including before returning a failed runtime to Colab.

## [0.1.13]

- If the dedicated deployment monitor cannot connect within 15 seconds, try reading status over the existing control terminal. Continue from the last confirmed log position on the same runtime and suppress repeated connection notices.
- Recognize the monitor's unique ready marker when it follows leftover terminal output on the same line.
- Open the runtime’s own log while a plugin is still deploying.
- Explain when a repository has safetensors weights, only a multimodal projector, or GGUF filenames without a recognized quantization.

## [0.1.12]

- Read deployment status and logs through a dedicated runtime monitor. Each response includes a random request identifier and a checksum. If a response is incomplete, Colaunch retries from the last confirmed log position. New terminals use unique handshake markers to ignore stale output. The installer keeps running on the same runtime while the monitor reconnects.

## [0.1.11]

- Reopen the Colab control terminal if deployment status replies stay incomplete. Continue tracking the installer and reading its logs on the same runtime. A terminal reconnect does not restart the installation or request a new accelerator.

## [0.1.10]

- Retry deployment status checks on the same runtime when Colab's terminal returns an incomplete command response, so a transient error no longer interrupts an installation. The app explains the terminal error if it persists.

## [0.1.9]

- Fix a deployment error where Colaunch reported that ComfyUI or another plugin had stopped while it was still starting. Colaunch now reads the runtime's process record correctly and captures the final log lines if the plugin exits.

## [0.1.8]

- Colaunch checks for updates on every platform: ten seconds after it starts, every 12 hours and when you come back to it. A new version shows above the account in the sidebar, or as a dot on Settings on phones, with its notes. On desktop **Update now** installs it; on Android **Download APK** gets the new APK; on iOS it opens the release to sideload. You can skip a version, and turn the checks off under **Settings → About**. Check by hand there too.
- Releases start with a table of what to download for each system. The other files are for updates and install scripts.
- Fewer files in each release: delta updates are made only from the version before. Older versions download the whole update.
- The Android APK is now signed with Colaunch's own key, the same for every release from now on, so later versions install over it. **Uninstall the Android app once before installing this version**: earlier APKs were signed with a different key each time.

## [0.1.7]

- Publish a runtime's port at a domain of your own through a named Cloudflare Tunnel, under the **Public links** risky feature. Paste a tunnel token you set up in Cloudflare Zero Trust, or give an API token and let Colaunch create the tunnel and the DNS record, reusing them the next time. It never overwrites a DNS record it didn't create.
- In API mode, the address can be protected with Cloudflare Access, so only the email addresses you list can open it.
- Cloudflare tokens stay in the system's keychain; the tunnel token reaches cloudflared through a private file on the runtime, never its command line. [docs/risky.md](docs/risky.md#your-own-domain)

## [0.1.6]

Risky features, under **Settings → Risky features**, all off by default. Each asks before it turns on, and says what it risks: Colab may end runtimes or restrict the account. [docs/risky.md](docs/risky.md)
- Public links: make a runtime's web, OpenAI or ComfyUI port reachable from the internet through a Cloudflare quick tunnel. Each link asks first and shows "Public on the internet" while it's open. cloudflared is downloaded on the runtime and checked against the SHA-256 GitHub publishes for it. An OpenAI API needs an API key before it can be made public. Links close when the runtime stops, and aren't kept across restarts.
- Aggressive grabbing: rounds of grabbing as often as every 3 seconds, instead of 10.
- Web tasks on the free tier: accounts without paid compute units can deploy tasks used through a web page, such as ComfyUI, after confirming each launch.
- Accounts on the free tier, or with no compute units left, can no longer deploy ComfyUI and other web tasks unless that setting is on. Colab's FAQ disallows using free runtimes mainly through a web interface.

## [0.1.5]

- Deploy text-to-image and text-to-video GGUFs with the built-in ComfyUI task. It chooses a quantization for the assigned GPU, downloads the companion files and prepares a workflow for the ComfyUI web interface.
- The Create page runs generation on a ready ComfyUI runtime. Set prompts, sizes, seeds and video settings, track or stop generation, and preview, save, share or regenerate results.
- Qwen-Image 2.1 Base and Turbo are supported, including `abenzerps/Qwen-Image-2.1-Turbo-Quantized`. Turbo uses the official eight-step schedule by default. Both use Comfy-Org's public Qwen3-VL W4A8 encoder and 2.1 VAE.
- The llama.cpp error for diffusion models now links to the built-in ComfyUI deployment with the repository filled in.

## [0.1.4]

- The Deploy page refuses image and video models made for ComfyUI, such as Qwen-Image or FLUX GGUFs, before a GPU is assigned: llama.cpp can't run them. The error says to use the ComfyUI task.
- Deploy logs no longer show terminal escape codes.
- GPU memory in the deploy log is in GiB, as GPUs are sold: a 40 GB A100 shows 40.
- Prebuilt llama.cpp for CUDA builds again, so deploying no longer compiles it on the runtime.

## [0.1.3]

Notifications
- Get notified on Telegram, Bark, ServerChan, PushPlus, ntfy, Discord or any webhook when a GPU is grabbed, a deployment is ready or fails, a runtime stops (and why), grabbing gives up, the balance drops below a threshold, or an account's sign-in expires. Each channel picks its own events, and has a test button.
- Telegram can go through your own API address, for networks that can't reach it directly.
- A channel can also be sent from the runtime itself when its watchdog stops it, so you hear about it with Colaunch closed. Off by default.
- Channel credentials stay in the system's keychain, and messages never include tokens or keys.

Tasks
- Plugins are now tasks: create and edit your own in the app, with fields, ports, a readiness check and a script.
- Share a task as a code, a .colaunch.json file or a link, and import one from any of them, or from colaunch:// links.
- Every import shows what the task will do first: the script it runs, the ports it forwards and whether it wants your Hugging Face token. Nothing runs until you start it.
- A community task library, kept in this repository: ComfyUI, Ollama and JupyterLab to start with. Contributions come by pull request.

## [0.1.2]

Security
- Script plugins only get your Hugging Face token when their plugin.json asks for it with "hf_token": true. The llama plugin keeps the token out of its script and away from llama-server.
- Plugins can only use files inside their own folder, and a plugin can't take another's ID.
- Prebuilt llama.cpp is checked against its SHA-256 before it runs; the source build is pinned to a release tag.
- The Hugging Face token goes only to https://huggingface.co, never to mirrors.
- Password fields, such as API keys, are kept in the system's keychain instead of settings.json and state.json; existing ones are moved there.
- The sign-in can't be cancelled by a stray request, and a pasted address must carry its state.
- Removing a port forward closes its open connections.
- Grabbing only asks on the account you chose: Colab forbids using several accounts to get around its limits.

Performance
- Reading a command's output on the runtime no longer slows down as the output grows (about 5,000× faster for 256 KB).
- Stopping a runtime can no longer freeze the window while its tunnel reconnects.
- Tunnel connections buffer at most 4 MiB each, and support half-closing.
- Fewer requests and redraws, and slower polling while the app is in the background on phones.
- Deploy progress takes one round trip per poll instead of three.

Interface
- First run walks through three steps: OAuth client, Google account, first model.
- The Deploy page has a bar at the bottom with a summary and the Launch button, and warns when there's no spending cap.
- Waiting for a GPU looks different from deploying, with the queue, the round and a countdown.
- Stopping asks the right question for the runtime's state.
- Common errors are explained in your language, with what to do next.
- Darker orange in light mode for readable text, a single column on narrow phones, larger touch targets, and back buttons.
- Free-tier accounts see what Colab restricts on them.

## [0.1.1]

- Closing the desktop window keeps deployments, retries and port forwards running. Reopen or quit Colaunch from the tray.
- Android keeps active work in a foreground service. iOS requests short background time and checks runtime connections when the app returns to the foreground.
- Background operation is enabled by default and can be turned off in Settings.

## [0.1.0] - 2026-11-25

The first release.

- One-click deployment of Hugging Face GGUF models with llama.cpp, with an OpenAI-compatible API, llama.cpp's web chat and a chat in the app. The best quantization that fits the GPU you got is picked, KV cache included; multimodal projectors come along.
- CPU, GPU, TPU and High-RAM runtimes, and a least GPU memory: a runtime with less is given back and another assigned.
- Grabbing a runtime: when Colab has no GPU to give, keep asking round after round, falling back to other accelerators in order, with a limit on the wait and a desktop notification once it's got.
- Cost protection enforced on the runtime by a watchdog, with the app closed too: stop on a schedule, when idle, at a spending cap and at a balance floor. Balance, rate and time left, live.
- Several Google accounts, with the balance of each.
- Port forwarding of any port of a runtime to 127.0.0.1, over Colab's own terminal connection.
- Plugins of a `plugin.json` and a bash script.
- English, Simplified Chinese and Traditional Chinese; light and dark themes.
- Windows, macOS, Linux, Android and iOS (sideloaded).
