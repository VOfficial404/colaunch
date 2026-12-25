# 模型 API 与反代 · Model APIs

[English](#english)

## 把已部署的模型接到其他客户端

1. 在「运行时」或「端口」找到目标服务，展开 **API / 反代**。只在本机调用时，复制已通过检查的本机 Base URL。端口冲突时请以这里显示的地址为准。
2. 需要从其他设备访问时，先读 [Colab 使用限制](https://research.google.com/colaboratory/faq.html#disallowed-activities)。在「设置 → 高风险功能」开启「允许生成公网分享链接」，回到服务，点击 **启用受保护的 API**。有旧的直连分享时先关闭它。
3. 网关在运行时的 `127.0.0.1` 上启动，此时外部仍无法访问。选择 **生成公网链接** 或 **发布到我的域名** 并确认。两种方式都由运行时上的 `cloudflared` 接入网关。本机转发断开不影响这条数据通路。
4. 在客户端填入对应端口的公网或域名 Base URL、网关 API 密钥和实际模型名。API Key 栏只填密钥。使用 HTTP 时发送 `Authorization: Bearer <网关密钥>`。不要把密钥放在网址里。

| 服务 | 客户端的 Base URL | 示例请求 |
| --- | --- | --- |
| llama.cpp、Ollama 或兼容任务 | 以 `/v1` 结尾 | `GET /v1/models`、`POST /v1/chat/completions` |
| 内置 ComfyUI 静态图模型的受保护网关 | 以 `/v1` 结尾 | `GET /v1/models`、`POST /v1/images/generations` |
| 原生 ComfyUI 图片与视频工作流 | 域名根路径 | `GET /system_stats`、`POST /prompt`、`GET /history/{id}`、`GET /view` |
| 自定义 `api` 任务 | 指定的基础路径，例如 `/api/v2` | 由部署的服务决定，例如 `POST /api/v2/embed` |
| 自定义 `web` 任务 | 域名根路径 | 以该服务文档为准。仅提供网页的服务可能没有可调用的 API |

网关保留后端协议。模型权重需要先由推理服务加载并提供 HTTP 接口。普通 TCP 端口只做本机转发。应用内聊天固定使用第一个 OpenAI 兼容端口，外部客户端可分别选用每个端口。

**临时隧道不支持 SSE**。用 [Quick Tunnel](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/#limitations) 测试聊天时设置 `stream=false`。需要流式输出时可选本机转发或自有域名隧道。若启用了 Cloudflare Access，客户端还要满足该域名的 Access 策略。浏览器登录页会让普通 API 客户端收到 HTML。

**自有域名**的 API 模式会将入口指向本次网关的端口。使用手动隧道令牌时，请在 Cloudflare 中把目标设为页面显示的「运行时反代上游」，例如 `http://127.0.0.1:45123`。每次重开网关后都要核对这个值。不要把云端的环回地址填入外部设备。

## 验证与调用

以下命令使用 Bash。用自己信任的 HTTPS 域名替换示例，`ORIGIN` 不含 `/v1`。第一条请求预期得到 `401` 和 `X-Colaunch-Gateway: 1`，说明到达鉴权入口。第二条请求的 `200` 和 `{"ok":true}` 表示网关可连接上游端口。用实际模型请求确认推理结果。

```bash
ORIGIN=https://models.example.com
curl -i "$ORIGIN/__colaunch/health"
read -rs -p 'Gateway key: ' GATEWAY_KEY
curl --fail-with-body -H "Authorization: Bearer $GATEWAY_KEY" "$ORIGIN/__colaunch/health"
```

OpenAI 兼容服务可先查模型，再将 `MODEL_ID` 换成返回的实际名称。

```bash
curl --fail-with-body -H "Authorization: Bearer $GATEWAY_KEY" "$ORIGIN/v1/models"
curl --fail-with-body "$ORIGIN/v1/chat/completions" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"MODEL_ID","messages":[{"role":"user","content":"你好"}],"stream":false}'
```

## 统一生图接口

在内置 ComfyUI 静态图模型的 **API / 反代** 页面复制「生图 API 地址」或「域名生图 API 地址」。这两个地址包含 `/v1`，适用于支持 OpenAI Images 的第三方客户端。普通 ComfyUI 本机端口和直连链接仍然使用原生工作流。请使用前面设置的 `ORIGIN` 和网关密钥。

```bash
curl --fail-with-body -H "Authorization: Bearer $GATEWAY_KEY" "$ORIGIN/v1/models"
curl --fail-with-body "$ORIGIN/v1/images/generations" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H 'Content-Type: application/json' \
  -d '{"prompt":"日出时的雪山与松林","size":"1024x1024","n":1,"response_format":"b64_json"}' \
  -o result.json
python3 -c 'import base64,json,pathlib; d=json.load(open("result.json")); pathlib.Path("result.png").write_bytes(base64.b64decode(d["data"][0]["b64_json"],validate=True))'
```

支持 Qwen-Image、Qwen-Image 2.1 及 Turbo、FLUX.1 Dev 与 Schnell、Z-Image 及 Turbo。网关在运行时读取当前部署、构建工作流、提交任务并取回输出。换模型请使用[模型中心](models.md)。图生图和 Wan 视频继续走创作页或原生工作流。

| 参数 | 规则 |
| --- | --- |
| `prompt` | 必填，非空，最多 4096 字符 |
| `model` | 可省略。指定时用 `GET /v1/models` 返回的 ID 或当前家族 ID |
| `n`、`size` | 1–4 张，默认 1 张。`auto` 或 `宽x高`，每边 256–2048 且为 16 的倍数，整批最多 4,194,304 像素 |
| `response_format` | 仅 `b64_json`，响应的 `data` 数组中每项对应一张 PNG |
| `seed`、`steps` | 省略 `seed` 或填 `-1` 使用随机种子，也可用 0 到 2⁶³−1 的整数。采样步数 1–100 |
| `cfg`、`negative_prompt` | `cfg` 大于 0 且最多 30，Schnell 不支持。负面提示最多 4096 字符，仅在对应模型支持时填写 |

请求体最多 64 KiB。编码前每张 PNG 最多 16 MiB，整批最多 32 MiB。网关最多等 600 秒，客户端和隧道可能更早超时。错误参数返回 `400`，模型不匹配返回 `404`，网关收到不支持的上游部署或异常结果时返回 `502`。长任务建议用原生异步工作流，避免重复提交。

## 分配密钥和额度

启用网关后，在 **API / 反代** 中添加密钥。给每个使用方单独分配密钥，设置累计请求上限和并发上限。主密钥同样可限额。`0` 表示该项不设单独上限。刷新可查看各密钥的请求数、活动连接数和双向流量。

- 每次被接纳的请求计一次，包含模型列表、后续参数错误和后端错误。一次批量出图按一次请求计算。原生工作流中的提交、查询和取图分别计数。健康探针、授权失败、被拒绝的路径及超额请求不占额度。
- 单密钥超过累计次数或并发限制时返回 `429`。提高上限后剩余次数按已用量计算。所有密钥仍共享单网关的 32 个连接槽。统计 HTTP 正文及 WebSocket 帧字节，排除 HTTP 头。
- 撤销子密钥会阻止新请求，已接纳的连接可以结束。各密钥共用端口授权范围，持有生图网关密钥的人也能提交原生 ComfyUI 工作流。不要把密钥交给不可信的用户。
- 计数与限额在云端网关进程内生效，关掉客户端仍生效。停止或重启网关会清空密钥和计数。按请求限额无法替代账号的计算单元保护。本机源端口和直连分享不经过此网关。

## 原生工作流

把导出的 API 格式工作流作为 `prompt` 字段的值保存到 `request.json`，提交后用响应中的 `prompt_id` 查询进度。WebSocket 客户端需要能在 `/ws` 的握手中发送 Authorization 请求头。

```bash
curl --fail-with-body -H "Authorization: Bearer $GATEWAY_KEY" "$ORIGIN/system_stats"
curl --fail-with-body "$ORIGIN/prompt" -H "Authorization: Bearer $GATEWAY_KEY" \
  -H 'Content-Type: application/json' --data-binary @request.json
unset GATEWAY_KEY
```

## 自定义任务

在任务编辑器里选「原生 HTTP API」，填写运行时端口和基础路径。下面是 `plugin.json` 的片段。脚本自行启动模型服务，并在需要时用 `COLAUNCH_SERVICE_KEY` 设置后端 Bearer 密钥。后端无需密钥时可省略 `bearer_field` 和密码字段。

```json
{
  "fields": [{"key": "service_key", "kind": "password", "required": true}],
  "ports": [{"name": "Embeddings", "remote": 8300, "local": 8300, "kind": "api", "path": "/api/v2", "bearer_field": "service_key"}]
}
```

例中网关允许 `/api/v2` 及其子路径，拒绝 `/api/v20` 和 `/admin`。网关密钥与后端密钥相互独立。不要把后端密钥写入脚本、路径、模型名或字段默认值。`web` 和根路径 `api` 允许持钥人访问整项服务，包括可能存在的管理接口。建议单独划出推理路径。ComfyUI 工作流也能调用已安装的节点，只向可信用户提供访问权限。

## 反代示例

如果另有 Nginx 服务，可以在现有 HTTPS `server` 中转发 OpenAI 接口。将 `models.example.com` 换成已配置的网关域名，并核对本机 CA 文件位置。该配置保留 `/v1`，透传调用方的 Bearer 密钥，关闭响应缓冲。客户端仍需自己提供密钥。

```nginx
location /v1/ {
    proxy_pass https://models.example.com;
    proxy_ssl_server_name on;
    proxy_ssl_verify on;
    proxy_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;
    proxy_http_version 1.1;
    proxy_set_header Host models.example.com;
    proxy_set_header Authorization $http_authorization;
    proxy_set_header Connection "";
    proxy_buffering off;
    proxy_read_timeout 300s;
}
```

## 关闭与限制

- 先关公网链接并断开域名，再关网关。重新启用会生成新密钥。客户端不把网关密钥保存在会话文件中。关闭应用窗口可能仅最小化到后台，电脑离线后云端进程也可能继续运行。重新连接时应用尝试清理之前的隧道和网关。无法确认关闭时请在原账号检查运行时。
- 认证通过的业务流量会更新闲置计时。失败的鉴权和健康探测不会更新。授权用户可以消耗 GPU 额度。支出保护按账号余额变化及可用费率估算，其他实例、充值和停机延迟都会影响它。
- 网关每个实例最多 32 个并发连接，业务连接空闲超时 300 秒。上传需要 `Content-Length`，上限 1 GiB，隧道还可能有更低的限制。网关不转发重定向、后端错误正文、Cookie 或任意自定义请求头。
- Colab 托管运行时禁止与交互式计算无关的网络服务以及连接远程代理，免费运行时还有额外限制。用途必须符合平台政策。长期在线或面向公众的服务请使用允许此用途的托管环境。

## English

Open **Runtimes** or **Ports → API / reverse proxy**. Use the verified local Base URL on the same device. For remote access, review [Colab's restrictions](https://research.google.com/colaboratory/faq.html#disallowed-activities). Managed runtimes prohibit connecting to remote proxies and hosting web services unrelated to interactive computing. Use appropriate hosting for persistent or public services.

Enable public links in **Settings → Risky features**, close any direct link for this service, then click **Enable protected API**. This starts a private listener on the runtime. Confirm a Quick Tunnel or named tunnel independently. In manual token mode, point Cloudflare at the **Runtime upstream** shown after each start. Clients need the public or domain Base URL and the gateway key. The runtime handles requests independently of local forwarding.

- Use the `/v1` Base URL once for OpenAI-compatible clients. Set `stream=false` on [Quick Tunnels](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/#limitations), which do not support SSE. A named tunnel or local relay can transport SSE.
- For built-in Qwen-Image, FLUX.1 and Z-Image deployments, use the protected gateway's `/v1` base, `GET /v1/models` and `POST /v1/images/generations`. The [curl example](#统一生图接口) saves the first `data[].b64_json` as a PNG. The request needs `prompt`. Optional parameters include `model`, `n` (1–4), `size` (`auto` or multiples of 16 between 256 and 2048), `seed`, `steps`, and `cfg` and `negative_prompt` where supported. Only `b64_json` is available. The batch may contain up to 4,194,304 pixels. The gateway waits up to 600 seconds. An intermediary may end the request sooner.
- Use the native ComfyUI workflow API for video, image inputs or asynchronous jobs. WebSocket clients must set the Authorization header on upgrade. The local ComfyUI port and direct links use the native protocol.
- Add a separate key per client. Set cumulative request limits and concurrent requests per key, including the primary key. Zero removes that individual limit. Refresh to see accepted requests, active connections and payload bytes in both directions, including WebSocket frames. The gateway returns `429` when a per-key limit is reached. Adjusting limits preserves counts. Revocation blocks new requests. Each admitted request counts once, even when the backend fails. Health probes and authorization failures are excluded.
- Keys share the port's authorized routes, including native ComfyUI workflows. Use trusted clients only. Runtime memory holds counters and limits until the gateway stops. Direct access bypasses them. Use account spending limits as well.
- For a native API task, see the [example manifest](#自定义任务). `path` scopes the published route and `bearer_field` binds an optional upstream password field. A `web` port or root API exposes all its service paths to key holders. Only share with trusted clients.
- See [curl examples](#验证与调用) and the [Nginx location](#反代示例). Unauthenticated health requests should receive the gateway's 401 challenge. An authenticated health request checks TCP connectivity. Verify inference separately. Cloudflare Access may require additional credentials.
- Disable both links before turning off the gateway. Start it again to rotate the in-memory key. Closing the app may leave cloud processes running until cleanup. Authorized traffic can incur charges. The gateway accepts 32 concurrent connections per port, fixed-length uploads up to 1 GiB and a 300-second idle timeout. Upstream restrictions also apply.
