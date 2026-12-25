package i18n

func init() {
	dict["usage.title"] = [3]string{"Key usage", "密钥用量", "金鑰用量"}
	dict["usage.hint"] = [3]string{"Refresh for current counts. Limits apply until the gateway stops. Zero means unlimited per key. All keys share 32 connections.", "刷新可查看最新用量。额度累计至网关停止，0 表示该密钥不限。所有密钥共用 32 个连接。", "重新整理可查看最新用量。額度累計至閘道停止，0 表示該金鑰不限。所有金鑰共用 32 個連線。"}
	dict["usage.master"] = [3]string{"Primary key", "主密钥", "主金鑰"}
	dict["usage.key"] = [3]string{"Key %d", "密钥 %d", "金鑰 %d"}
	dict["usage.requests"] = [3]string{"Requests %d / %s", "请求 %d / %s", "請求 %d / %s"}
	dict["usage.active"] = [3]string{"Active %d / %s", "活动连接 %d / %s", "使用中連線 %d / %s"}
	dict["usage.up"] = [3]string{"Uploaded %d B", "上行 %d B", "上傳 %d B"}
	dict["usage.down"] = [3]string{"Downloaded %d B", "下行 %d B", "下載 %d B"}
	dict["usage.unlimited"] = [3]string{"unlimited", "不限", "不限"}
	dict["usage.adjust"] = [3]string{"Edit limits", "调整限额", "調整限額"}
	dict["usage.add"] = [3]string{"Add key", "添加密钥", "新增金鑰"}
	dict["usage.revoke"] = [3]string{"Revoke", "撤销密钥", "撤銷金鑰"}
	dict["usage.confirm"] = [3]string{"Confirm revocation", "确认撤销", "確認撤銷"}
	dict["usage.limit"] = [3]string{"Total request limit", "累计请求额度", "累計請求額度"}
	dict["usage.concurrent"] = [3]string{"Connection limit", "并发上限", "並行連線上限"}
	dict["usage.failed"] = [3]string{"Gateway changes could not be confirmed. Refresh to check the current limits.", "无法确认网关是否已更新，请刷新核对限额。", "無法確認閘道是否已更新，請重新整理以核對限額。"}
	dict["usage.busy"] = [3]string{"Updating…", "更新中…", "更新中…"}
	dict["usage.unavailable"] = [3]string{"Wait for the gateway to be ready.", "请等待网关就绪。", "請等待閘道就緒。"}
	dict["usage.invalid"] = [3]string{"Check the key and its limits.", "请检查密钥及限额。", "請檢查金鑰及限額。"}
}
