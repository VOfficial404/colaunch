package i18n

func init() {
	dict["runtime.release_pending"] = [3]string{
		"Runtime %s may still be billed. Stop was not confirmed. Retry stopping it with %s.",
		"运行时 %s 仍可能在计费。尚未确认停止，请使用账号 %s 重试停止。",
		"執行階段 %s 仍可能在計費。尚未確認停止，請使用帳號 %s 重試停止。",
	}
	dict["runtime.owner_missing"] = [3]string{
		"Runtime %s may still be billed. Sign back in with %s to reconnect or stop it.",
		"运行时 %s 仍可能在计费。请重新登录原账号 %s，再连接或停止运行时。",
		"執行階段 %s 仍可能在計費。請重新登入原帳號 %s，再連線或停止執行階段。",
	}
}
