package i18n

func init() {
	for key, text := range modelUIDict {
		dict[key] = text
	}
}

var modelUIDict = map[string][3]string{
	"modelui.quickSSE":      {"Quick Tunnels do not support SSE. Set stream to false or use a named tunnel for streaming.", "临时隧道不支持 SSE。请关闭流式输出（stream=false），流式聊天可用自有域名隧道。", "臨時通道不支援 SSE。請關閉串流輸出（stream=false），串流聊天可用自有網域通道。"},
	"modelui.rootScope":     {"Anyone with the key can call all HTTP paths on this service. A dedicated API path gives narrower access.", "持有密钥的人能调用该服务的全部 HTTP 路径，可能包括管理接口。可在任务中单独指定 API 路径来缩小范围。", "持有金鑰的人能呼叫此服務的全部 HTTP 路徑，可能包含管理介面。可在任務中單獨指定 API 路徑來縮小範圍。"},
	"modelui.copyFailed":    {"Could not copy the key", "无法复制密钥", "無法複製金鑰"},
	"modelui.disconnecting": {"Disconnecting the domain…", "正在断开域名…", "正在中斷網域…"},
	"modelui.title":         {"API / reverse proxy", "API / 反代", "API / 反向代理"},
	"modelui.checking":      {"Checking local HTTP…", "正在检查本机 HTTP…", "正在檢查本機 HTTP…"},
	"modelui.verified":      {"Local HTTP available", "本机 HTTP 可用", "本機 HTTP 可用"},
	"modelui.unavailable":   {"Local HTTP unavailable", "本机 HTTP 不可用", "本機 HTTP 無法使用"},
	"modelui.openai":        {"OpenAI compatible. Base URL includes /v1. Try GET /v1/models or POST /v1/chat/completions.", "兼容 OpenAI。Base URL 已含 /v1。常用 GET /v1/models 或 POST /v1/chat/completions。", "相容 OpenAI。Base URL 已含 /v1。常用 GET /v1/models 或 POST /v1/chat/completions。"},
	"modelui.comfy":         {"ComfyUI native API. Use GET /system_stats or POST /prompt with a workflow in API format.", "ComfyUI 原生 API。用 GET /system_stats 查看状态，或用 POST /prompt 提交 API 格式工作流。", "ComfyUI 原生 API。用 GET /system_stats 查看狀態，或用 POST /prompt 提交 API 格式工作流程。"},
	"modelui.native":        {"Native API at %s. Use the service’s client and paths. The proxy preserves the protocol.", "原生 API 基础路径为 %s。按服务文档选择客户端和路径，反代保留原协议。", "原生 API 基礎路徑為 %s。依服務文件選擇用戶端和路徑，反向代理保留原協定。"},
	"modelui.web":           {"Web root (/). This script may only serve a page. Check its docs for API paths and OpenAI support.", "Web 根路径为 /。脚本可能只提供网页，API 路径和 OpenAI 兼容性请查脚本文档。", "Web 根路徑為 /。指令碼可能只提供網頁，API 路徑和 OpenAI 相容性請查指令碼文件。"},
	"modelui.local":         {"Local Base URL", "本机 Base URL", "本機 Base URL"},
	"modelui.public":        {"Public Base URL", "公网 Base URL", "公開 Base URL"},
	"modelui.domain":        {"Domain Base URL", "域名 Base URL", "網域 Base URL"},
	"modelui.localKey":      {"Source API key", "源 API 密钥", "來源 API 金鑰"},
	"modelui.copy":          {"Copy %s", "复制%s", "複製%s"},
	"modelui.gateway":       {"Protected gateway", "受保护的网关", "受保護的閘道"},
	"modelui.direct":        {"Direct link bypasses gateway", "直连链接绕过网关", "直連連結略過閘道"},
	"modelui.target":        {"%s gateway (port %d)", "%s 网关（端口 %d）", "%s 閘道（連接埠 %d）"},
	"modelui.closeDirect":   {"Close direct links and disconnect the source domain before enabling the gateway.", "请先关闭源端口的直连分享并断开域名，再启用网关。", "請先關閉來源連接埠的直連分享並中斷網域，再啟用閘道。"},
	"modelui.noKey":         {"For a new key, open API / reverse proxy and enable the protected gateway.", "也可展开「API / 反代」，启用受保护的网关来生成新密钥。", "也可展開「API / 反向代理」，啟用受保護的閘道來產生新金鑰。"},
	"modelui.loopback":      {"The gateway listens only on runtime loopback. To go public, confirm a link or domain separately. Local forwarding is optional.", "网关仅监听运行时环回地址。公网访问需另行确认分享或绑定域名，无需本机转发。", "閘道僅監聽執行階段回送位址。公開存取需另行確認分享或綁定網域，無需本機轉送。"},
	"modelui.start":         {"Enable protected API", "启用受保护的 API", "啟用受保護的 API"},
	"modelui.starting":      {"Starting gateway…", "正在启动网关…", "正在啟動閘道…"},
	"modelui.stopping":      {"Stopping gateway…", "正在关闭网关…", "正在關閉閘道…"},
	"modelui.upstream":      {"Runtime upstream", "运行时反代上游", "執行階段代理上游"},
	"modelui.key":           {"Gateway API key", "网关 API 密钥", "閘道 API 金鑰"},
	"modelui.bearer":        {"Authorization: Bearer <gateway key>\nPaste just the key into the API key field. Stop and restart the gateway to rotate it.", "Authorization: Bearer <网关密钥>\nAPI Key 栏只填密钥。关闭后重新启用网关可换钥。", "Authorization: Bearer <閘道金鑰>\nAPI Key 欄只填金鑰。關閉後重新啟用閘道可更換金鑰。"},
	"modelui.closeLinks":    {"Close the public link and disconnect the domain before stopping the gateway.", "请先关闭公网分享并断开域名，再关闭网关。", "請先關閉公開分享並中斷網域，再關閉閘道。"},
	"modelui.stop":          {"Stop gateway", "关闭网关", "關閉閘道"},
}
