package i18n

func init() {
	for key, text := range shareHealthDict {
		dict[key] = text
	}
}

var shareHealthDict = map[string][3]string{
	"share.launch_port":          {"Starting cloudflared on Colab for port %d…", "正在 Colab 上为端口 %d 启动 cloudflared…", "正在 Colab 上為連接埠 %d 啟動 cloudflared…"},
	"share.runtime_unavailable":  {"Could not reach the Colab control connection to start cloudflared. %s", "无法通过 Colab 控制连接启动 cloudflared。%s", "無法透過 Colab 控制連線啟動 cloudflared。%s"},
	"share.launch_failed":        {"Could not confirm that Colab launched the cloudflared job. %s", "无法确认 Colab 已启动 cloudflared 任务。%s", "無法確認 Colab 已啟動 cloudflared 工作。%s"},
	"share.process_unconfirmed":  {"The Colab startup log did not show cloudflared reaching the download or executable check.", "Colab 启动日志中未看到 cloudflared 进入下载或可执行文件检查阶段。", "Colab 啟動記錄中未見 cloudflared 進入下載或執行檔檢查階段。"},
	"share.download_unconfirmed": {"Colab did not finish downloading or checking cloudflared.", "Colab 未完成 cloudflared 的下载或检查。", "Colab 未完成 cloudflared 的下載或檢查。"},
	"share.api_not_seen":         {"Colab attempted to run cloudflared. The startup log did not show a request to the Cloudflare quick tunnel API.", "Colab 已尝试运行 cloudflared，启动日志中未看到对 Cloudflare 快速隧道 API 的请求。", "Colab 已嘗試執行 cloudflared，啟動記錄中未見對 Cloudflare 快速通道 API 的請求。"},
	"share.api_unconfirmed":      {"cloudflared started, but the Cloudflare quick tunnel API produced no address in the startup log.", "cloudflared 已启动，但启动日志中未出现 Cloudflare 快速隧道 API 分配的地址。", "cloudflared 已啟動，但啟動記錄中未出現 Cloudflare 快速通道 API 配發的位址。"},
	"share.edge_unconfirmed":     {"Cloudflare assigned an address, but cloudflared did not report a registered Cloudflare connection during startup.", "Cloudflare 已分配地址，但 cloudflared 启动期间未报告已注册的 Cloudflare 连接。", "Cloudflare 已配發位址，但 cloudflared 啟動期間未回報已註冊的 Cloudflare 連線。"},
	"share.process_exit":         {"cloudflared exited with code %s.", "cloudflared 已退出，退出码为 %s。", "cloudflared 已結束，結束代碼為 %s。"},
	"share.log_status":           {"The Colab log command exited with code %d.", "Colab 日志命令的退出码为 %d。", "Colab 記錄命令的結束代碼為 %d。"},
	"share.logs_unavailable":     {"Could not read the Colab startup log. %s", "无法读取 Colab 启动日志。%s", "無法讀取 Colab 啟動記錄。%s"},
	"share.invalid_address":      {"No valid trycloudflare.com tunnel address was reported.", "未收到有效的 trycloudflare.com 隧道地址。", "未收到有效的 trycloudflare.com 通道位址。"},
	"share.invalid_probe_path":   {"The path for the HTTP check is invalid.", "HTTP 检查路径无效。", "HTTP 檢查路徑無效。"},
	"share.address_assigned":     {"Cloudflare assigned port %d the address %s. Checking it from this app…", "Cloudflare 为端口 %d 分配了地址 %s，正在从本 App 检查…", "Cloudflare 為連接埠 %d 配發了位址 %s，正在從本 App 檢查…"},
	"share.edge_challenge":       {"Cloudflare returned a browser challenge (HTTP %d). The service is unconfirmed.", "Cloudflare 返回了浏览器验证（HTTP %d），服务状态未确认。", "Cloudflare 傳回了瀏覽器驗證（HTTP %d），服務狀態未確認。"},
	"share.http_unconfirmed":     {"The public URL returned HTTP %d. The requested endpoint's health is unconfirmed.", "公网地址返回 HTTP %d，请求的端点是否健康仍未确认。", "公開網址傳回 HTTP %d，所請求端點的健康狀態仍未確認。"},
	"share.comfy_unconfirmed":    {"The public /system_stats reply did not contain valid ComfyUI system statistics.", "公网 /system_stats 响应中没有有效的 ComfyUI 系统统计数据。", "公開 /system_stats 回應中沒有有效的 ComfyUI 系統統計資料。"},
	"share.app_unreachable":      {"This app received no HTTP response from the public URL. %s", "本 App 未收到公网地址的 HTTP 响应。%s", "本 App 未收到公開網址的 HTTP 回應。%s"},
	"share.api_anonymous":        {"The public check was anonymous. A protected API can reject anonymous requests.", "公网检查使用匿名请求，受保护的 API 可能会拒绝。", "公開檢查使用匿名請求，受保護的 API 可能會拒絕。"},
	"share.origin_curl":          {"No HTTP status received on Colab (curl exit code %d).", "在 Colab 上没有收到 HTTP 状态码（curl 退出码 %d）。", "在 Colab 上沒有收到 HTTP 狀態碼（curl 結束代碼 %d）。"},
	"share.origin_unconfirmed":   {"Could not confirm an HTTP response from the service inside Colab. %s", "无法确认 Colab 内的服务有 HTTP 响应。%s", "無法確認 Colab 內的服務有 HTTP 回應。%s"},
	"share.origin_unchecked":     {"Could not run the service check inside Colab. %s", "无法在 Colab 内运行服务检查。%s", "無法在 Colab 內執行服務檢查。%s"},
	"share.origin_answered":      {"The service inside Colab answered HTTP %d.", "Colab 内的服务返回 HTTP %d。", "Colab 內的服務傳回 HTTP %d。"},
	"share.public_answered":      {"The public URL answered this app with HTTP %d. Try the same URL in the external app to check its access.", "公网地址向本 App 返回了 HTTP %d。可在外部应用里打开同一地址，确认该应用是否能访问。", "公開網址向本 App 傳回了 HTTP %d。可在外部應用程式開啟同一網址，確認該應用程式能否存取。"},
	"share.comfy_answered":       {"ComfyUI answered this app through the public URL (HTTP %d). Try the same URL in the external app to check its access.", "本 App 通过公网地址收到了 ComfyUI 响应（HTTP %d）。可在外部应用里打开同一地址，确认该应用是否能访问。", "本 App 透過公開網址收到了 ComfyUI 回應（HTTP %d）。可在外部應用程式開啟同一網址，確認該應用程式能否存取。"},
	"share.redirect_answered":    {"The public URL answered this app with HTTP %d. The redirect destination and external app access are unconfirmed.", "公网地址向本 App 返回了 HTTP %d。跳转目标和外部应用能否访问仍未确认。", "公開網址向本 App 傳回了 HTTP %d。重新導向目標和外部應用程式能否存取仍未確認。"},
	"share.port_diagnostic":      {"Public link for port %d. %s", "端口 %d 的公网链接。%s", "連接埠 %d 的公開連結。%s"},
	"share.closing_port":         {"Closing the public link to port %d…", "正在关闭端口 %d 的公网链接…", "正在關閉連接埠 %d 的公開連結…"},
	"share.close_unconfirmed":    {"Could not confirm the tunnel was closed. Use the close or cancel action to retry. %s", "无法确认隧道已关闭。可再次使用关闭或取消操作。%s", "無法確認通道已關閉。可再次使用關閉或取消操作。%s"},
	"share.stop_status":          {"The Colab stop command did not confirm shutdown (exit code %d).", "Colab 停止命令未确认隧道已关闭（退出码 %d）。", "Colab 停止命令未確認通道已關閉（結束代碼 %d）。"},
	"share.account_missing":      {"The Colab account is unavailable.", "Colab 账号不可用。", "Colab 帳戶無法使用。"},
}
