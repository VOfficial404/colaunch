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
| 内置 ComfyUI 图片与视频任务 | 域名根路径 | `GET /system_stats`、`POST /prompt`、`GET /history/{id}`、`GET /view` |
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

ComfyUI 使用原生工作流。把导出的 API 格式工作流作为 `prompt` 字段的值保存到 `request.json`，提交后用响应中的 `prompt_id` 查询进度。WebSocket 客户端需要能在 `/ws` 的握手中发送 Authorization 请求头。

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
- ComfyUI accepts native API-format workflows wrapped in `prompt`. WebSocket clients must set the Authorization header on upgrade. Plain TCP and model files without an HTTP inference server have no automatic HTTP API.
- For a native API task, see the [example manifest](#自定义任务). `path` scopes the published route and `bearer_field` binds an optional upstream password field. A `web` port or root API exposes all its service paths to key holders. Only share with trusted clients.
- See [curl examples](#验证与调用) and the [Nginx location](#反代示例). Unauthenticated health requests should receive the gateway's 401 challenge. An authenticated health request checks TCP connectivity. Verify inference separately. Cloudflare Access may require additional credentials.
- Disable both links before turning off the gateway. Start it again to rotate the in-memory key. Closing the app may leave cloud processes running until cleanup. Authorized traffic can incur charges. The gateway accepts 32 concurrent connections per port, fixed-length uploads up to 1 GiB and a 300-second idle timeout. Upstream restrictions also apply.
