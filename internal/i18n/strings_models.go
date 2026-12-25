package i18n

func init() {
	for k, v := range modelCenterDict {
		dict[k] = v
	}
}

var modelCenterDict = map[string][3]string{
	"models.image_domain":     {"Images API on your domain", "域名生图 API 地址", "網域生圖 API 位址"},
	"models.estimate":         {"Estimated VRAM %.1f GiB", "预计显存 %.1f GiB", "預估顯示記憶體 %.1f GiB"},
	"models.unavailable_vram": {"GPU memory readings are unavailable for this runtime.", "当前运行时没有可用的显存读数。", "目前執行階段沒有可用的顯示記憶體讀數。"},
	"models.switching":        {"Switching models. Wait for the service to restart.", "正在切换模型，请等待服务重新启动。", "正在切換模型，請等候服務重新啟動。"},
	"nav.models":              {"Models", "模型中心", "模型中心"},
	"models.empty":            {"Deploy a llama.cpp or ComfyUI model to manage weights on its runtime.", "部署一个 llama.cpp 或 ComfyUI 模型后，就能在这里管理运行时上的权重。", "部署一個 llama.cpp 或 ComfyUI 模型後，就能在這裡管理執行階段上的權重。"},
	"models.busy":             {"Wait for the current runtime operation to finish.", "请等当前运行时操作完成。", "請等目前的執行階段操作完成。"},
	"models.unavailable":      {"Reconnect the runtime with its original account.", "请用原账号重新连接运行时。", "請用原帳號重新連線至執行階段。"},
	"models.credentials":      {"Restore the original service credentials before switching.", "请先恢复原服务的凭据，再切换模型。", "請先還原原服務的憑證，再切換模型。"},
	"models.invalid":          {"Enter an owner/repository and an optional GGUF quantization.", "请输入 用户/仓库，可在末尾加 :Q4_K_M 指定量化。", "請輸入 使用者/儲存庫，可在末尾加 :Q4_K_M 指定量化。"},
	"models.sharing":          {"Before switching, close the API gateway and disconnect all public links and domains.", "切换前请先关闭 API 网关，断开公网链接和域名。", "切換前請先關閉 API 閘道，中斷公開連結和網域。"},
	"models.protected":        {"Files in use or missing from this snapshot cannot be removed. Refresh the list.", "不能删除使用中或已变化的文件。请刷新列表。", "無法刪除使用中或已變更的檔案。請重新整理清單。"},
	"models.refresh_failed":   {"Could not verify the cache. Refresh before trying again.", "无法确认缓存状态，请刷新列表后重试。", "無法確認快取狀態，請重新整理清單後再試。"},
	"models.restored":         {"The switch failed. The previous model is running again. %s", "切换失败，已重新启动原模型。%s", "切換失敗，已重新啟動原模型。%s"},
	"models.pending":          {"The active model is unconfirmed. Wait for the switch to finish or retry it here. The runtime may still incur charges.", "尚未确认当前模型。请等待切换结束，若已中断可在这里重试。运行时可能仍在计费。", "尚未確認目前模型。請等待切換結束，若已中斷可在這裡重試。執行階段可能仍在計費。"},
	"models.switched":         {"Switched to %s", "已切换到 %s", "已切換至 %s"},
	"models.downloaded":       {"Cached %s on this runtime", "已将 %s 缓存到此运行时", "已將 %s 快取至此執行階段"},
	"models.removed":          {"Removed the selected weights from the runtime.", "已从运行时删除所选权重。", "已從執行階段刪除所選權重。"},
	"models.active":           {"Current model", "当前模型", "目前模型"},
	"models.working":          {"Checking the runtime…", "正在检查运行时…", "正在檢查執行階段…"},
	"models.switch":           {"Switch model", "切换模型", "切換模型"},
	"models.switch_confirm":   {"Download %s and restart this service on the same runtime? This interrupts external requests. A different ComfyUI repository clears the previous LoRA. Billing and stop limits continue.", "要下载 %s 并在当前运行时重启服务吗？外部请求会中断。更换 ComfyUI 仓库会取消原 LoRA。计费和停止限制照常生效。", "要下載 %s 並在目前的執行階段重新啟動服務嗎？外部請求會中斷。更換 ComfyUI 儲存庫會取消原 LoRA。計費和停止限制照常生效。"},
	"models.delete":           {"Delete weights", "删除权重", "刪除權重"},
	"models.delete_confirm":   {"Permanently delete %s and all its shards from this runtime? Shared dependencies and Drive copies stay in place.", "确定从此运行时永久删除 %s 及其全部分片吗？共享依赖和云盘副本会保留。", "確定從此執行階段永久刪除 %s 及其全部分片嗎？共用相依項目和雲端硬碟副本會保留。"},
	"models.add":              {"Add a model", "添加模型", "新增模型"},
	"models.repo":             {"Hugging Face GGUF repository", "Hugging Face GGUF 仓库", "Hugging Face GGUF 儲存庫"},
	"models.download":         {"Download only", "仅下载", "僅下載"},
	"models.help":             {"Use the same engine. Add :Q4_K_M to select a quantization. Downloading keeps the current service running and uses runtime disk and time.", "请选择同一推理引擎支持的模型。末尾可加 :Q4_K_M 指定量化。仅下载会保留当前服务，仍占用运行时磁盘和计费时间。", "請選擇同一推論引擎支援的模型。末尾可加 :Q4_K_M 指定量化。僅下載會保留目前服務，仍占用執行階段磁碟和計費時間。"},
	"models.cache":            {"Runtime model cache", "运行时模型缓存", "執行階段模型快取"},
	"models.scan":             {"Read cache", "读取缓存", "讀取快取"},
	"models.scan_help":        {"List GGUF weights on this runtime. Shared encoders, projectors, LoRAs and incomplete downloads are excluded.", "查看此运行时的 GGUF 权重。共享编码器、视觉投影、LoRA 和未完成的下载不计入列表。", "查看此執行階段的 GGUF 權重。共用編碼器、視覺投影、LoRA 和未完成的下載不計入清單。"},
	"models.summary":          {"%d models · %.2f GiB · checked at %s", "%d 个模型 · %.2f GiB · %s 更新", "%d 個模型 · %.2f GiB · %s 更新"},
	"models.truncated":        {"Cache scan limit reached. The list may be incomplete.", "缓存条目过多，列表可能不完整。", "快取項目過多，清單可能不完整。"},
	"models.files":            {"%d files · %.2f GiB", "%d 个文件 · %.2f GiB", "%d 個檔案 · %.2f GiB"},
	"models.locked":           {"Protected", "受保护", "受保護"},
	"models.generating":       {"Finish or stop the current generation before switching.", "请先结束当前对话回复或创作任务，再切换模型。", "請先結束目前對話回覆或創作工作，再切換模型。"},
	"models.images":           {"Use the gateway key with GET /v1/models or POST /v1/images/generations. Images return as b64_json.", "用网关密钥调用 GET /v1/models 或 POST /v1/images/generations。图片以 b64_json 返回。", "用閘道金鑰呼叫 GET /v1/models 或 POST /v1/images/generations。圖片以 b64_json 傳回。"},
	"models.image_base":       {"Images API base", "生图 API 地址", "生圖 API 位址"},
	"models.environment":      {"Deployment cache", "部署环境缓存", "部署環境快取"},
	"models.environment_help": {"Repeated deployments on one runtime reuse compatible software and model files. Releasing the runtime removes its local cache.", "同一运行时重复部署会复用兼容的软件环境和模型文件。释放运行时会清除本地缓存。", "同一執行階段重複部署會重用相容的軟體環境和模型檔案。釋放執行階段會清除本機快取。"},
	"models.drive":            {"Reuse verified downloads on mounted Google Drive", "在已挂载的 Google 云端硬盘上复用已校验的下载", "在已掛載的 Google 雲端硬碟上重用已驗證的下載"},
	"models.drive_help":       {"Off by default. If Drive is already mounted, verified files including private weights may be copied to MyDrive/Colaunch-cache-v1. This uses Drive storage. Check sharing and licenses. Turning this off keeps existing copies.", "默认关闭。开启后若已挂载云盘，校验通过的文件（含私有权重）可能会复制到 MyDrive/Colaunch-cache-v1，占用云盘空间。请检查共享权限和模型许可。关闭后保留已有副本。", "預設關閉。啟用後若已掛載雲端硬碟，驗證通過的檔案（含私人權重）可能會複製到 MyDrive/Colaunch-cache-v1，占用雲端硬碟空間。請檢查共用權限和模型授權。關閉後保留既有副本。"},
	"models.drive_on":         {"Drive caching is enabled for verified downloads on mounted storage.", "已开启云盘缓存，挂载后会复用通过校验的下载。", "已啟用雲端硬碟快取，掛載後會重用通過驗證的下載。"},
}
