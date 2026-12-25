package i18n

func init() {
	dict["gateway.missing_key"] = [3]string{"This API requires its upstream password. Supply it when deploying the task.", "此接口需要上游密钥，请在部署任务时填写对应的密码字段。", "此介面需要上游金鑰，請在部署任務時填寫對應的密碼欄位。"}
	dict["gateway.source"] = [3]string{"Choose an HTTP port declared by the running plugin.", "请选择运行中的插件声明的 HTTP 端口。", "請選擇執行中外掛宣告的 HTTP 連接埠。"}
	dict["gateway.runtime"] = [3]string{"Start the runtime before sharing.", "请先启动运行时再共享。", "請先啟動執行階段再分享。"}
	dict["gateway.close_links"] = [3]string{"Close both the public link and the domain on this port first.", "请先关闭此端口的公开链接并断开域名。", "請先關閉此連接埠的公開連結並中斷網域連線。"}
	dict["gateway.stop_first"] = [3]string{"Stop the existing API gateway first.", "请先停止现有的 API 网关。", "請先停止現有的 API 閘道。"}
	dict["gateway.required"] = [3]string{"Share this API through a protected gateway.", "请通过受保护的网关共享此 API。", "請透過受保護的閘道分享此 API。"}
	dict["gateway.start_failed"] = [3]string{"The protected API gateway could not start. Check the runtime and API credentials.", "受保护的 API 网关启动失败。请检查运行时和 API 凭据。", "受保護的 API 閘道啟動失敗。請檢查執行階段和 API 憑證。"}
	dict["gateway.stop_failed"] = [3]string{"Gateway shutdown is unconfirmed. Retry stopping it.", "无法确认网关已停止。请重试停止操作。", "無法確認閘道已停止。請重試停止操作。"}
	dict["gateway.stale"] = [3]string{"Previous tunnels or gateways may still be running. Restart the app to retry cleanup before sharing again.", "之前的隧道或网关可能仍在运行。请重启应用以重试清理，再进行共享。", "先前的通道或閘道可能仍在執行。請重新啟動應用程式以重試清理，再進行分享。"}
	dict["gateway.verified"] = [3]string{"The gateway requested a bearer token (HTTP %d).", "网关要求提供 Bearer 令牌（HTTP %d）。", "閘道要求提供 Bearer 權杖（HTTP %d）。"}
	dict["gateway.unverified"] = [3]string{"Gateway authentication could not be confirmed (HTTP %d).", "无法确认网关身份验证（HTTP %d）。", "無法確認閘道驗證（HTTP %d）。"}
	dict["gateway.domain_failed"] = [3]string{"Domain connection failed. Check the tunnel token, permissions and runtime.", "域名连接失败。请检查隧道令牌、权限和运行时。", "網域連線失敗。請檢查通道權杖、權限和執行階段。"}
	dict["gateway.domain_stop"] = [3]string{"The domain tunnel may still be running. Retry disconnecting it.", "域名隧道可能仍在运行。请重试断开连接。", "網域通道可能仍在執行。請重試中斷連線。"}
}
