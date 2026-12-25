package i18n

func init() {
	dict["agent.gw_invalid"] = [3]string{"Invalid API gateway port, service type or key.", "API 网关端口、服务类型或密钥无效。", "API 閘道連接埠、服務類型或金鑰無效。"}
	dict["agent.gw_start"] = [3]string{"Could not confirm API gateway startup on Colab.", "无法确认 API 网关已在 Colab 上启动。", "無法確認 API 閘道已在 Colab 上啟動。"}
	dict["agent.gw_stop"] = [3]string{"Could not confirm API gateway shutdown on Colab.", "无法确认 Colab 上的 API 网关已停止。", "無法確認 Colab 上的 API 閘道已停止。"}
}
