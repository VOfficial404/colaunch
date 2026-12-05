package i18n

func init() {
	for key, text := range shareUIDict {
		dict[key] = text
	}
}

// shareUIDict holds the words the Runtimes and Ports pages show around a
// public link. The diagnostics themselves come from shareHealthDict.
var shareUIDict = map[string][3]string{
	"share.ui_assigned":   {"Assigned address", "已分配地址", "已配發位址"},
	"share.ui_checking":   {"Checking the assigned address from this app…", "正在从本 App 检查已分配的地址…", "正在從本 App 檢查已配發的位址…"},
	"share.ui_unverified": {"Not verified: this address has not passed a check", "未验证：此地址尚未通过检查", "未驗證：此位址尚未通過檢查"},
	"share.ui_exposed":    {"The tunnel may still let anyone with this address reach the port", "隧道仍可能让拿到此地址的任何人访问该端口", "通道仍可能讓取得此位址的任何人存取該連接埠"},
	"share.ui_verified":   {"This app reached the service through this address", "本 App 已通过此地址访问到服务", "本 App 已透過此位址存取到服務"},
	"share.ui_recheck":    {"Check again", "重新检查", "重新檢查"},
	"share.ui_stopping":   {"Closing the public link…", "正在关闭公网链接…", "正在關閉公開連結…"},
	"share.ui_no_forward": {"No local forward", "无本机转发", "無本機轉送"},
}
