# 模型中心与部署缓存

[English](#english)

## 在同一台机器上换模型

打开侧栏的 **模型中心**。手机上可从「设置 → 模型中心」或运行时卡片进入。先选择已有的 llama.cpp 或 ComfyUI 运行时。卡片显示当前账号、服务、模型、显存读数、内存和磁盘用量。多台机器使用相同模型时，按运行时标识区分。

1. 在「添加模型」里输入同一推理引擎支持的 Hugging Face GGUF 仓库，例如 `unsloth/Qwen3-8B-GGUF:Q4_K_M`。省略量化后缀会按机器容量自动选择。
2. 选 **仅下载** 可预先准备权重，原服务继续运行。下载使用当前运行时的磁盘和计费时间。可在运行时日志里跟踪进度。
3. 选 **读取缓存** 或页首的刷新按钮，查看主权重、大小、分片数和可估算的显存需求。实际读数是整张 GPU 的用量。列表里的估算假设权重完全放入显存，实际占用还受上下文、分辨率和卸载策略影响。
4. 结束应用内正在进行的生成，关闭 API 网关、直连分享和自有域名。选 **切换模型** 并确认。Colaunch 先检查并下载新模型，再在同一运行时重启原服务。外部客户端的请求可能中断。确认就绪后再重开需要的分享。详细步骤见 [模型 API 配置](model-api.md)。
5. 删除时核对文件名。确认后会移除该组主权重、所有分片及对应的校验记录。当前权重受保护。列表变化或缓存正在写入时，刷新后再试。此操作不会删除共享编码器、视觉投影、LoRA、工作流或云盘副本。

切换沿用原账号、端口、上下文、上游密钥和费用保护，不再申请 GPU。更换 ComfyUI 仓库会重新检测模型家族并取消原 LoRA。缓存命中后仍需要访问仓库来确认可用文件及量化。仓库名无法从缓存目录唯一还原时，可以在「添加模型」手动填写完整仓库名。

若下载失败，现有服务继续运行。若重启失败，应用会尝试一次恢复原模型。若两次启动都未确认或切换时退出应用，请从模型中心重新指定目标。**运行时可能仍在计费**，不用时请去「运行时」停止它并确认释放。

## 哪些文件会复用

| 范围 | 复用条件 |
| --- | --- |
| 同一运行时的 ComfyUI 和 GGUF 节点 | 仓库来源、固定提交和跟踪文件匹配。Python、Torch、CUDA、GPU、依赖清单及已安装包的指纹匹配并通过导入检查时跳过重复安装。 |
| 同一运行时的 llama.cpp | 按来源、版本和硬件选择安装目录，检查文件清单并探测可执行程序。自定义 CUDA 下载需要 HTTPS 以及 GitHub 摘要或 `.sha256` 文件。无法验证时尝试源码构建。 |
| 运行时本地模型 | 上游提供 SHA-256 时重新计算并核对，可接续未完成的下载。缺少上游校验值时，仅在文件长度、来源及本地摘要都匹配时复用。 |
| 可选的 Google Drive | 只复用有上游 SHA-256 的模型文件和预编译包。恢复时先复制到运行时并校验。Python 环境、代码仓库和源码构建产物留在当前运行时。 |

释放运行时会丢失它的本地缓存。**云盘缓存默认关闭**。若需要跨运行时复用，先自行将 Google Drive 挂载在 `/content/drive`，然后开启「设置 → 部署环境缓存」中的开关。Colaunch 不会代为挂载。已挂载时，符合条件的新下载会保存到 `MyDrive/Colaunch-cache-v1`。这个目录可能包含私有模型，请检查模型许可、剩余容量和共享范围。关闭开关不会删除已有副本。缓存不会保存 Hugging Face 令牌、API 密钥或账号凭据。

## English

Open **Models** in the sidebar, under **Settings** on a phone, or on a runtime card. Select a running built-in llama.cpp or ComfyUI session. Check the account and runtime ID when several sessions serve the same model.

- Enter a compatible Hugging Face repository, optionally followed by a quantization such as `:Q4_K_M`. **Download only** stages the weights without restarting the service. Downloads still consume disk space and billable runtime time.
- **Read cache** lists main GGUF weights and complete shard groups. The GPU meter is for the whole device. Per-model estimates assume full GPU residency. Changes to context, resolution and offloading affect actual memory use.
- End in-app generation and disconnect public links, domains and gateways before choosing **Switch model**. Colaunch checks the repository, stages weights, then restarts the same engine. Requests can be interrupted. Account, hardware, budget, stop time and service settings stay with the original runtime. Changing ComfyUI repositories clears the previous LoRA. If the new service fails, Colaunch tries to start the previous model once. Retry an unconfirmed switch or stop the runtime to avoid further charges.
- **Delete weights** removes the selected group and checksum records after confirmation. It preserves active weights, shared dependencies and Drive copies. Refresh after changes. Ambiguous repository names must be entered manually.

Compatible installations are reused on the same runtime. ComfyUI checks its source, Python, Torch, CUDA and installed dependencies. llama.cpp verifies its cached files and executable. Custom CUDA packages require HTTPS and a published checksum, with a source build as fallback. Model downloads use size and hash checks before replacement.

**Drive caching is off by default.** Enable it under **Settings → Deployment cache** only for a trusted Drive already mounted at `/content/drive`. New downloads with upstream SHA-256 digests, including private weights and prebuilt packages, can be copied to `MyDrive/Colaunch-cache-v1`. Check permissions, licensing and available storage. Copies are verified on restore. Package environments, source checkouts, credentials and locally built binaries stay out of Drive. Disabling the setting keeps existing copies. Local caches disappear with the runtime.
