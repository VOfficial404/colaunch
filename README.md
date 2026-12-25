<div align="center">
<img src="resources/icon.png" width="112" alt="">

# Colaunch

**Run models on Google Colab's GPUs from your desktop and your phone.**

Windows · macOS · Linux · Android · iOS — one small native app, written in Go with [MyGo](https://mygo.run)

English · [简体中文](README.zh-CN.md)

[![Test](https://github.com/VOfficial404/colaunch/actions/workflows/test.yml/badge.svg)](https://github.com/VOfficial404/colaunch/actions/workflows/test.yml)
[![Release](https://img.shields.io/github/v/release/VOfficial404/colaunch)](https://github.com/VOfficial404/colaunch/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

<img src="docs/images/runtimes-desktop-dark-en.png" width="760" alt="Runtimes">
</div>

## What it does

- 🚀 **One-click model deployment** — paste a Hugging Face GGUF repository and Colaunch gets a Colab GPU, runs the model with llama.cpp, and hands you an **OpenAI-compatible API** and a **web chat**. It looks at the GPU it actually got and picks **the best quantization that fits**, KV cache included.
- 🎨 **Images and videos** — deploy diffusion GGUFs with the built-in ComfyUI task, including Qwen-Image 2.1 Base and Turbo, FLUX.1, Z-Image and Wan. Generate on the **Create** page or open the ready workflow in ComfyUI's web interface. [ComfyUI guide](docs/comfyui.md)
- 🖥 **Any hardware** — CPU, GPU, TPU, High-RAM. Set **the least GPU memory** you'll take: an A100 comes with 40 or 80 GB at random, and one with too little is given back and another assigned, automatically.
- 🎯 **Grab a GPU when there are none** — Colab often has nothing to give: Colaunch keeps asking, round after round and falls back to the other accelerators you tick, on the account you chose. A desktop notification tells you once it got one.
- 💰 **Cost protection** — stop on a schedule and when idle, **enforced on the runtime itself so they hold with the app closed**; plus a spending cap and a balance floor. Balance, burn rate and how long it lasts, live.
- 👥 **Several Google accounts** — manage them together, switch any time, see every account's balance.
- 🔌 **Port forwarding** — any port of the runtime on your `127.0.0.1`, through Colab's own connection: no ngrok, no cloudflared, nothing public.
- 🧩 **Tasks** — deploying a model is just the built-in task. Make your own in the app's editor (a form, ports and a bash script), share it as a file, a share code or a `colaunch://import` link, or install one from the [community library](tasks/). Every imported task shows its full script for review before it installs ([docs](docs/plugins.md)).
- 🌏 English, 简体中文, 繁體中文 · light and dark.

<p align="center">
<img src="docs/images/deploy-desktop-light-en.png" width="560" alt="Deploy">
<img src="docs/images/accounts-phone-dark-en.png" width="200" alt="Accounts on a phone">
</p>

## Download

Get the app for your system from the [latest release](https://github.com/VOfficial404/colaunch/releases/latest):

| System | File |
|---|---|
| Windows 10/11 (x64, ARM64) | `colaunch-setup-*.exe` |
| macOS 13+ (Apple Silicon, Intel) | `colaunch-*.dmg` |
| Linux (x64, ARM64) | `.deb`, `.rpm`, `.AppImage` or `.tar.gz` |
| Android 8+ | `.apk` |
| iOS 17+ | `.ipa`, for sideloading with AltStore, SideStore, Sideloadly or TrollStore |

The desktop apps update themselves.

## Getting started

1. **Set an OAuth client.** Colab only lets in the OAuth clients it knows: see [docs/oauth.md](docs/oauth.md). On a desktop with Google's [Colab extension for VS Code](https://marketplace.visualstudio.com/items?itemName=Google.colab) installed (or Cursor, Windsurf, Antigravity), **Accounts → Import from VS Code** does it in one click.
2. **Add a Google account** under Accounts, and sign in in the browser. Add as many as you like.
3. **Deploy.** Type a repository, as `unsloth/Qwen3-8B-GGUF`, pick the hardware and the limits, and press **Launch**.
4. When it's ready, the runtime's card shows the API's address — `http://127.0.0.1:8080/v1` — the model's name, and a button to open the web chat. Or chat in the app.

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{"model": "Qwen3-8B", "messages": [{"role": "user", "content": "Hello!"}]}'
```

Open **API / reverse proxy** under **Runtimes** or **Ports** to copy the actual Base URL and model name. Colaunch picks a free local port if the preferred one is busy.

For access from another device, enable public links under **Settings → Risky features**, then **Enable protected API** on the model port. Confirm a public link or named tunnel separately. The gateway and tunnel run on Colab independently of local forwarding. Each gateway supports multiple keys with separate request and concurrency limits. Use OpenAI-compatible clients with llama.cpp or Ollama, call `POST /v1/images/generations` on a protected image gateway, submit native ComfyUI workflows, or declare an HTTP API path for a custom task. [Gateway setup and client examples](docs/model-api.md#english)

Open **Models** to download, switch and delete GGUF weights on an existing llama.cpp or ComfyUI runtime. Check current GPU memory use against the estimates in the cache list. Compatible software is reused on that runtime. Drive caching is optional and off by default. [Model and cache guide](docs/models.md#english)

For images and videos, select **Images and videos (ComfyUI)** on **Deploy** and enter a diffusion GGUF repository, such as `abenzerps/Qwen-Image-2.1-Turbo-Quantized`. Use **Create** on the running session or **Open** beside its ComfyUI address. Colab may terminate free managed runtimes used primarily through a web UI for content generation, and it prohibits deepfakes on all managed runtimes. [Setup, workflows and GPU guidance](docs/comfyui.md)

## Risky features

**Settings → Risky features** has three switches, all off by default: public links to a runtime's web pages and APIs through a Cloudflare quick tunnel, grabbing as often as every 3 seconds, and deploying web tasks such as ComfyUI on Colab's free tier. None of them gets around Colab's rules, but each makes it likelier that Colab ends a runtime or restricts the account, at your own risk. Turning one on asks first. Public links can also go to a domain of your own through a Cloudflare Tunnel, optionally behind Cloudflare Access. [What each does and how to turn it off](docs/risky.md)

## Background operation

Enabled by default. You can turn it off in **Settings → Background operation**.

- **Windows, macOS and Linux.** Closing the window keeps retries, deployments, quota updates and port forwarding running. Reopen Colaunch from the tray or Dock, or launch it again. If the tray is unavailable, Colaunch minimizes to the taskbar. Choose **Quit Colaunch** to stop local background work. Local work pauses when the computer sleeps.
- **Android.** A foreground service covers active runtimes and deployment retries. Allow notifications to reopen Colaunch from its ongoing notification. The service stops when the last task ends. Android 15 and later limit the time a `dataSync` service can run in the background. Opening the app lets the service resume.
- **iOS.** Colaunch requests a short extension for ongoing work. Local retries and port forwarding pause when iOS suspends the app. Returning to Colaunch continues pending retries and checks runtime connections. If iOS terminates the process or you force-quit it, Colaunch can reconnect to saved runtimes on launch. Start any pending GPU request again.

The schedule and idle timeouts already installed on a Colab runtime run independently.

## How it works

```
Local client → 127.0.0.1 → Jupyter relay ─────────────┐
                                                      ├→ model service on Colab
External client → Cloudflare → protected API gateway ─┘
                    optional       on the runtime
```

- Colaunch uses the same Colab endpoints as Google's own [Colab extension for VS Code](https://github.com/googlecolab/colab-vscode): it assigns and unassigns runtimes, and reads the account's compute units.
- Local web and API traffic uses a dedicated Jupyter kernel. Deployment commands and TCP forwards use SSH with a terminal fallback. Public access is off by default.
- The runtime **watchdog** asks Colab to unassign the machine on an installed schedule, idle timeout or estimated budget deadline. Deadline estimates require a known consumption rate. Other runtimes on the same account can affect the balance. Check protection status and any release warnings in the app.
- The llama plugin downloads a prebuilt llama.cpp for CUDA ([built by this repository](.github/workflows/llama-cuda.yml)), or builds it when that doesn't run, and the GGUF files, then serves them with `llama-server`.

More in [docs/architecture.md](docs/architecture.md).

## Build

You need Go 1.27 or later. Desktop builds need nothing else; Android needs the Android SDK and iOS needs Xcode.

```sh
git clone https://github.com/VOfficial404/colaunch
cd colaunch
go tool mygo dev          # run it, rebuilding as you edit
go test ./...             # tests, the views included
go tool mygo build        # package it for this machine
go tool mygo build -platform android
```

Builds can come with an OAuth client, so users needn't set one:

```sh
MYGO_LDFLAGS="-X colaunch/internal/core.defaultClientID=… -X colaunch/internal/core.defaultClientSecret=…" go tool mygo build
```

## Notes

- Colab forbids using several accounts to get around its limits, and on the free tier it may end runtimes used through a web UI instead of a notebook at any time ([restricted activities](https://research.google.com/colaboratory/faq.html#disallowed-activities)). Colaunch only grabs on the account you pick, and doesn't fake activity to stop Colab reclaiming idle runtimes.
- Colaunch is not affiliated with Google. Colab's [terms](https://research.google.com/colaboratory/tos_v5.html) and [limitations](https://research.google.com/colaboratory/faq.html#limitations-and-restrictions) apply to what you run.
- Compute units cost money. The limits help, but check the balance Colab shows too.
- Refresh tokens stay in the system's keychain (Keychain, Credential Manager, Secret Service).

## License

[MIT](LICENSE). Icons from [Lucide](https://lucide.dev) (ISC).
