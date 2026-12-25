package i18n

func init() {
	dict["budget.refresh"] = [3]string{"Cannot verify the balance for the spending cap. Refresh the account balance and retry.", "无法确认支出上限所需的余额。请刷新账户余额后重试。", "無法確認支出上限所需的餘額。請重新整理帳戶餘額後重試。"}
	dict["budget.exhausted"] = [3]string{"Spending cap or balance floor reached. Refresh the balance and review the limits before retrying.", "已达到支出上限或余额下限。请刷新余额并检查限额后重试。", "已達支出上限或餘額下限。請重新整理餘額並檢查限額後重試。"}
	dict["budget.legacy"] = [3]string{"Stopping because the initial balance is unknown. Refresh the balance and start a new session.", "初始余额未知，正在请求停止。请刷新余额后重新启动会话。", "初始餘額未知，正在請求停止。請重新整理餘額後重新啟動工作階段。"}
	dict["budget.unchanged"] = [3]string{"Limits unchanged. The initial or current balance is unknown. Refresh the balance and start a new session with the cap.", "限额未更改。初始或当前余额未知，请刷新余额后带支出上限重新启动会话。", "限額未變更。初始或目前餘額未知，請重新整理餘額後設定支出上限並重新啟動工作階段。"}
	dict["budget.local"] = [3]string{"Rate or balance unavailable. Keep the app open for balance checks on successful refreshes. Offline spending limits cannot be guaranteed.", "费率或余额暂不可用。请保持应用开启，每次成功刷新余额时会检查限额。关闭应用后无法保证费用限制生效。", "費率或餘額暫時無法取得。請保持應用程式開啟，每次成功重新整理餘額時會檢查限額。關閉後無法保證費用限制生效。"}
	dict["budget.sync_failed"] = [3]string{"Could not update the runtime spending deadline. Keep the app open and refresh the balance to retry.", "远端费用截止时间更新失败。请保持应用开启，刷新余额重试。", "遠端費用截止時間更新失敗。請保持應用程式開啟，重新整理餘額重試。"}
	dict["budget.synced"] = [3]string{"Updated the runtime spending deadline at the current rate.", "已按当前费率更新远端费用截止时间。", "已依目前費率更新遠端費用截止時間。"}
	dict["budget.schedule"] = [3]string{"stop at %s", "%s 停止", "%s 停止"}
	dict["budget.idle"] = [3]string{"idle %.0f min", "空闲 %.0f 分钟", "閒置 %.0f 分鐘"}
	dict["budget.deadline"] = [3]string{"estimated spending deadline %s", "预计费用截止时间 %s", "預計費用截止時間 %s"}
	dict["budget.remote"] = [3]string{"Runtime watchdog configured for %s.", "远端已设置停机条件（%s）。", "遠端已設定停機條件（%s）。"}
}
