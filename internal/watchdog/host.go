package watchdog

import "time"

const (
	// Allow newly enabled NTP daemons time to synchronize.
	clockFor = 30 * time.Minute

	// staUnsync is STA_UNSYNC from <linux/timex.h>, cleared once NTP synchronizes.
	staUnsync = 0x0040
)

// ClockUnsynced is false when the kernel clock status is unavailable.
func ClockUnsynced() bool {
	status, ok := ClockStatus()
	return ok && status&staUnsync != 0
}

// ClockFinding skips checks when kernel clock status is unavailable.
func ClockFinding(status int32, ok bool) *Finding {
	if !ok || status&staUnsync == 0 {
		return nil
	}
	return &Finding{
		Key: "clock", Severity: Warning, For: clockFor,
		Summary:   "系统时钟没有经 NTP 同步：登录验证码与会话的过期、异地备份上传（S3 拒收偏差超过 15 分钟的请求）和证书校验都依赖准确时间",
		SummaryEN: "the system clock is not synchronized by NTP: sign-in code and session expiry, off-site uploads (S3 refuses requests more than 15 minutes off) and certificate checks all depend on it",
		Hint:      "timedatectl; sudo timedatectl set-ntp true (https://docs.felismc.com/en/operations/troubleshooting#clock)",
	}
}
