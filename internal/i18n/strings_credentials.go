package i18n

func init() {
	dict["secrets.title"] = [3]string{"Credentials", "凭据", "憑證"}
	dict["secrets.unavailable"] = [3]string{"Credential storage is unavailable. Check access and save again before closing the app.", "凭据存储不可用。请检查访问权限，并在关闭应用前重新保存。", "憑證儲存空間無法使用。請檢查存取權限，並在關閉應用程式前重新儲存。"}
	dict["notice.sync_failed"] = [3]string{"Runtime notification sync failed. Previous channels may still receive notices. Colaunch will retry.", "运行时通知同步失败。原渠道可能仍会收到通知，Colaunch 将重试。", "執行階段通知同步失敗。原管道可能仍會收到通知，Colaunch 將重試。"}
	dict["notice.synced"] = [3]string{"The watchdog will send %d notification(s) when it stops the runtime.", "看门狗停止运行时时将发送 %d 条通知。", "看門狗停止執行階段時將傳送 %d 則通知。"}
	dict["notice.invalid_runtime"] = [3]string{"A runtime notification channel has invalid settings and was skipped.", "一个运行时通知渠道配置无效，已跳过。", "一個執行階段通知管道設定無效，已略過。"}
}
