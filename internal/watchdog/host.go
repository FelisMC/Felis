package watchdog

import (
	"fmt"
	"net"
	"strings"
	"time"
)

const (
	addressFor = 5 * time.Minute
	// Allow newly enabled NTP daemons time to synchronize.
	clockFor = 30 * time.Minute

	// staUnsync is STA_UNSYNC from <linux/timex.h>, cleared once NTP synchronizes.
	staUnsync = 0x0040
)

// AddressFinding skips empty or invalid expected addresses.
func AddressFinding(want string, held []net.IP) *Finding {
	ip := net.ParseIP(want)
	if ip == nil {
		return nil
	}
	var now []string
	for _, h := range held {
		if h.Equal(ip) {
			return nil
		}
		if !h.IsLoopback() && !h.IsLinkLocalUnicast() {
			now = append(now, h.String())
		}
	}
	current := strings.Join(now, ", ")
	if current == "" {
		current = "无 / none"
	}
	return &Finding{
		Key: "host-address", Severity: Critical, For: addressFor,
		Summary: fmt.Sprintf("本机已不再持有安装时的地址 %s（现在是：%s）：k3s 节点、网络策略和面板证书仍指向旧地址",
			want, current),
		SummaryEN: fmt.Sprintf("this host no longer holds %s, the address the install was made on (it has: %s): the k3s node, the network policies and the panel certificate still point at it",
			want, current),
		Hint: "give the host its old address back (a DHCP reservation or a static address); https://docs.felismc.com/en/operations/troubleshooting#host-address-changed",
	}
}

func HostAddresses() ([]net.IP, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			out = append(out, n.IP)
		}
	}
	return out, nil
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

func EdgeFenceFinding(accessConfigured, present bool, detail string) *Finding {
	if !accessConfigured || present {
		return nil
	}
	suffix := ""
	if d := strings.TrimSpace(detail); d != "" {
		suffix = " (" + d + ")"
	}
	return &Finding{
		Key:       "edge-fence",
		Severity:  Critical,
		For:       0,
		Summary:   "Cloudflare 访问模式已启用，但面板端口封锁表 inet felis_edge 不存在：面板端口可能暴露在公网" + suffix,
		SummaryEN: "Cloudflare Access is enabled, but nftables table inet felis_edge is missing: the panel port may be directly reachable from the internet" + suffix,
		Hint:      "sudo systemctl restart felis-edge-fence.service (or reapply Cloudflare Tunnel in Platform settings -> Access)",
	}
}
