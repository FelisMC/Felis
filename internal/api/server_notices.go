package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/metrics"
)

const (
	// Events older than serverNoticeMaxAge are marked handled without mail.
	serverNoticeMaxAge = time.Hour
	// crashMailHold lets a crash settle so that further crashes and the restart outcome land in the same mail.
	crashMailHold = 3 * time.Minute
	// serverNoticeRetryEvery spaces the attempts for a server whose mail reached no recipient.
	serverNoticeRetryEvery = 2 * time.Minute

	noticeTime       = "2006-01-02 15:04 MST"
	noticeSettingsZh = "通知设置位于服务器页面的「设置」标签页。\n"
	noticeSettingsEn = "Notification settings are in the Settings tab of the server's page.\n"
)

var (
	errMailBudget       = errors.New("install-wide mail budget spent")
	errServerMailBudget = errors.New("mail budget of this server spent")
)

func (a *API) NotifyServerEvents(ctx context.Context) error {
	feeds, err := a.Cluster.ServerEventFeeds(ctx)
	if err != nil {
		return fmt.Errorf("list server events: %w", err)
	}
	now := a.now()
	for i := range feeds {
		if err := a.mailServerEvents(ctx, &feeds[i], now); err != nil {
			log.Printf("api: lifecycle mail for %s: %v", feeds[i].Name, err)
		}
	}
	return nil
}

// unmailedEvents ignores a mark above the newest event, which a recreated server inherits from its predecessor.
func unmailedEvents(f *ServerEventFeed) []ServerEvent {
	mailed := f.Mailed
	if n := len(f.Events); n > 0 && f.Events[n-1].Seq < mailed {
		mailed = 0
	}
	var pending []ServerEvent
	for _, ev := range f.Events {
		if ev.Seq > mailed {
			pending = append(pending, ev)
		}
	}
	return pending
}

// staysDown reports an event after which the server runs again only when a person acts.
func staysDown(events []ServerEvent) bool {
	return slices.ContainsFunc(events, func(ev ServerEvent) bool {
		return ev.Stopping || ev.Type == v1alpha1.EventStartFailed
	})
}

func crashSettling(pending []ServerEvent, now time.Time) bool {
	first := slices.IndexFunc(pending, func(ev ServerEvent) bool { return ev.Type == v1alpha1.EventCrashed })
	return first >= 0 && now.Sub(pending[first].At) < crashMailHold && !staysDown(pending)
}

func (a *API) mailServerEvents(ctx context.Context, f *ServerEventFeed, now time.Time) error {
	pending := unmailedEvents(f)
	if len(pending) == 0 || crashSettling(pending, now) {
		return nil
	}
	last := pending[len(pending)-1]
	var mail []ServerEvent
	for i, ev := range pending {
		if now.Sub(ev.At) <= serverNoticeMaxAge && mailWorthy(f.Notify, pending, i) {
			mail = append(mail, ev)
		}
	}
	if len(mail) > 0 && !f.System {
		retryKey := "notice:server:" + f.Name
		if !a.otpLimiter().allowed(retryKey, serverNoticeRetryEvery) {
			return nil
		}
		subject, body := renderServerNotice(f, mail, a.panelURL())
		_, err := a.sendServerNotice(ctx, f.Name, subject, body)
		// The budget of one server drops the mails of a crash loop, but never the one that needs a person.
		if err != nil && (!errors.Is(err, errServerMailBudget) || staysDown(mail)) {
			a.otpLimiter().record(retryKey)
			return err
		}
	}
	return a.Cluster.MarkEventsMailed(ctx, f.Name, last.Seq)
}

func isProblem(ev ServerEvent) bool {
	switch ev.Type {
	case v1alpha1.EventCrashed, v1alpha1.EventEvicted, v1alpha1.EventHostRestarted, v1alpha1.EventStartFailed,
		v1alpha1.EventDiskWarning, v1alpha1.EventDiskFull:
		return true
	case v1alpha1.EventStopped:
		return ev.Reason == v1alpha1.ReasonWakeFailed || ev.Reason == v1alpha1.ReasonHibernationLost
	}
	return false
}

func mailWorthy(n ServerNotify, batch []ServerEvent, i int) bool {
	ev := batch[i]
	switch ev.Type {
	case v1alpha1.EventStarted:
		return (n.Started && ev.Reason != v1alpha1.ReasonRestarted) || (n.Problems && i > 0 && isProblem(batch[i-1]))
	case v1alpha1.EventStopped:
		if isProblem(ev) {
			return n.Problems || n.Stopped
		}
		// A stop caused by a problem is already in that problem's mail.
		return n.Stopped && !(n.Problems && ev.Reason != "" && ev.Reason != v1alpha1.StopIdle && ev.Reason != v1alpha1.StopExited)
	}
	return n.Problems && isProblem(ev)
}

// sendServerNotice fails only when a mail was due and no recipient got it; only delivered mail spends the budgets.
func (a *API) sendServerNotice(ctx context.Context, server, subject, body string) (delivered bool, err error) {
	to, err := a.Repo.ServerNoticeRecipients(ctx, server)
	if err != nil {
		return false, fmt.Errorf("resolve recipients: %w", err)
	}
	if len(to) == 0 {
		return false, nil
	}
	sender, ok := a.mailer(ctx).(noticeSender)
	if !ok {
		return false, nil
	}
	if ok, _ := a.serverNoticeGate().peek(server); !ok {
		metrics.MailTotal.WithLabelValues("notice", "limited").Inc()
		return false, errServerMailBudget
	}
	var failed error
	for _, addr := range to {
		if ok, _ := a.takeMail(mailServerNotice); !ok {
			metrics.MailTotal.WithLabelValues("notice", "throttled").Inc()
			failed = errors.Join(failed, errMailBudget)
			break
		}
		if err := sender.SendNotice(ctx, addr, subject, body); err != nil {
			a.mailGate().refund(mailGateKey)
			metrics.MailTotal.WithLabelValues("notice", "failed").Inc()
			failed = errors.Join(failed, err)
			continue
		}
		metrics.MailTotal.WithLabelValues("notice", "sent").Inc()
		delivered = true
	}
	if !delivered {
		return false, failed
	}
	a.serverNoticeGate().take(server)
	if failed != nil {
		log.Printf("api: mail about %s missed a recipient: %v", server, failed)
	}
	return true, nil
}

func serverLabel(name, displayName string) string {
	if displayName == "" || displayName == name {
		return name
	}
	return displayName + " (" + name + ")"
}

// eventRank orders events by how much a subject line should lead with them.
func eventRank(ev ServerEvent) int {
	switch {
	case ev.Stopping:
		return 5
	case ev.Type == v1alpha1.EventDiskFull:
		return 5
	case ev.Type == v1alpha1.EventStartFailed:
		return 4
	case ev.Type == v1alpha1.EventCrashed:
		return 3
	case ev.Type == v1alpha1.EventHostRestarted, ev.Type == v1alpha1.EventEvicted:
		return 2
	case ev.Type == v1alpha1.EventDiskWarning:
		return 2
	case ev.Type == v1alpha1.EventStopped && isProblem(ev):
		return 2
	case ev.Type == v1alpha1.EventStopped:
		return 1
	}
	return 0
}

func renderServerNotice(f *ServerEventFeed, events []ServerEvent, panel string) (subject, body string) {
	lead := events[0]
	for _, ev := range events[1:] {
		if eventRank(ev) >= eventRank(lead) {
			lead = ev
		}
	}
	zhHead, enHead := eventHeadline(lead)
	label := serverLabel(f.Name, f.DisplayName)
	subject = "Felis 服务器 " + label + " " + zhHead + " · Server " + label + " " + enHead

	var zh, en strings.Builder
	fmt.Fprintf(&zh, "服务器 %s：\n", label)
	fmt.Fprintf(&en, "Server %s:\n", label)
	for _, ev := range events {
		when := ev.At.UTC().Format(noticeTime)
		zhLine, enLine := eventLine(ev)
		fmt.Fprintf(&zh, "· %s %s\n", when, zhLine)
		fmt.Fprintf(&en, "· %s %s\n", when, enLine)
	}
	if panel != "" {
		fmt.Fprintf(&zh, "在控制台查看：%s/servers/%s\n", panel, f.Name)
		fmt.Fprintf(&en, "Open it in the console: %s/servers/%s\n", panel, f.Name)
	}
	zh.WriteString(noticeSettingsZh)
	en.WriteString(noticeSettingsEn)
	return subject, zh.String() + "\n" + en.String()
}

func eventHeadline(ev ServerEvent) (zh, en string) {
	switch ev.Type {
	case v1alpha1.EventDiskWarning:
		return "磁盘配额接近上限", "is nearing its disk quota"
	case v1alpha1.EventDiskFull:
		if ev.Reason == v1alpha1.DiskUnmeasured {
			return "磁盘用量无法统计", "has disk usage that cannot be measured"
		}
		return "磁盘配额已满", "reached its disk quota"
	case v1alpha1.EventStarted:
		return "已启动", "started"
	case v1alpha1.EventStopped:
		switch ev.Reason {
		case v1alpha1.ReasonWakeFailed:
			return "唤醒失败，已重新启动", "could not wake and started again"
		case v1alpha1.ReasonHibernationLost:
			return "的休眠进程已丢失", "lost its hibernated process"
		}
		return "已停止", "stopped"
	case v1alpha1.EventStartFailed:
		return "启动失败", "failed to start"
	case v1alpha1.EventHostRestarted:
		if ev.Stopping {
			return "在主机重启后保持停止", "stays stopped after a host restart"
		}
		return "在主机重启后恢复运行", "resumed after a host restart"
	case v1alpha1.EventEvicted:
		if ev.Reason == v1alpha1.ReasonNodeDisk {
			return "因主机磁盘空间不足被终止", "was ended because the host ran out of disk space"
		}
		return "因主机内存不足被终止", "was ended because the host ran out of memory"
	}
	if ev.Stopping {
		return "崩溃后已停止", "stopped after crashing"
	}
	return "进程意外退出", "crashed"
}

func eventLine(ev ServerEvent) (zh, en string) {
	switch ev.Type {
	case v1alpha1.EventDiskWarning:
		return "世界卷用量已达到磁盘配额的 90%，请在「设置 → 资源」中增加「存储」，或清理文件。",
			"The world volume has used at least 90% of its disk quota; raise Storage under Settings → Resources, or remove unneeded files."
	case v1alpha1.EventDiskFull:
		if ev.Reason == v1alpha1.DiskUnmeasured {
			return "世界卷的磁盘用量连续三次统计失败，无法确认用量低于配额，启动和重启已受限制，运行中的服务器不受影响。请减少文件数量，统计成功后限制解除。",
				"The disk usage of the world volume could not be measured three times in a row, so it cannot be confirmed to be below the quota. " +
					"Starting and restarting are blocked; a running server is not affected. " +
					"Reduce its number of files; a successful measurement removes the restriction."
		}
		if ev.Stopping {
			return "世界卷已达到磁盘配额，正在正常停服。请在「设置 → 资源」中增加「存储」，或清理文件；下一次用量统计后可重新启动。",
				"The world volume reached its disk quota, so the server is stopping normally. " +
					"Raise Storage under Settings → Resources, or remove files; it can start again after the next usage measurement."
		}
		return "世界卷已达到磁盘配额，暂不能启动。请在「设置 → 资源」中增加「存储」，或清理文件；下一次用量统计后可启动。",
			"The world volume reached its disk quota, so the server cannot start. " +
				"Raise Storage under Settings → Resources, or remove files; it can start after the next usage measurement."
	case v1alpha1.EventStarted:
		return "服务器已启动。", "The server started."
	case v1alpha1.EventStopped:
		switch ev.Reason {
		case v1alpha1.StopIdle:
			return "服务器无人在线，已自动停止。", "The server sat empty and stopped on its own."
		case v1alpha1.StopExited:
			return "服务器进程已正常退出（例如在游戏内执行了 /stop），服务器保持停止。", "The server process exited normally (for example after /stop in game), so the server stays stopped."
		case v1alpha1.StopCrashed, v1alpha1.StopCrashLimit:
			return "服务器在崩溃后停止。", "The server stopped after crashing."
		case v1alpha1.StopHostRestart:
			return "服务器在主机重启后保持停止。", "The server stayed stopped after a host restart."
		case v1alpha1.StopDiskFull:
			return "服务器已因磁盘配额限制而停止。", "The server was stopped by its disk quota."
		case v1alpha1.ReasonWakeFailed:
			return "冻结的进程无法恢复，服务器已从休眠前保存的世界重新启动。",
				"The frozen process could not resume; the server started again from the world saved before hibernation."
		case v1alpha1.ReasonHibernationLost:
			return "冻结的进程已不存在（例如主机曾重启），休眠前保存的世界已保留。",
				"The frozen process no longer exists, for example after a host restart; the world saved before hibernation is kept."
		}
		return "服务器已停止。", "The server stopped."
	case v1alpha1.EventStartFailed:
		zh, en = "服务器启动失败，自动重试次数已用完", "The server failed to start and its automatic retries are spent"
		switch ev.Reason {
		case v1alpha1.ReasonStartupTimeout:
			zh, en = zh+"（启动超时）", en+" (the start timed out)"
		case v1alpha1.ReasonReadinessTimeout:
			zh, en = zh+"（RCON 未响应）", en+" (RCON never answered)"
		}
		return zh + "。请查看日志后在控制台重新启动。", en + ". Check the log, then start it again from the console."
	case v1alpha1.EventHostRestarted:
		if ev.Stopping {
			return "主机曾重启（例如断电）。该服务器设置为主机重启后不恢复运行，现保持停止。",
				"The host restarted, for example after a power loss. The server is set not to resume and stays stopped."
		}
		return "主机曾重启（例如断电），服务器正在恢复运行。",
			"The host restarted, for example after a power loss, and the server is resuming."
	case v1alpha1.EventEvicted:
		if ev.Reason == v1alpha1.ReasonNodeDisk {
			return "主机磁盘空间不足，系统终止了服务器，磁盘空间恢复后重新启动。",
				"The host ran out of disk space and ended the server; it starts again once space is free."
		}
		return "主机内存不足，系统终止了服务器，平台随后重新启动它。",
			"The host ran out of memory and ended the server; the platform starts it again."
	}
	zh, en = crashCause(ev)
	switch {
	case !ev.Stopping && ev.Limit > 0:
		return fmt.Sprintf("%s，已自动重启（连续第 %d 次，上限 %d 次）。", zh, ev.Crashes, ev.Limit),
			fmt.Sprintf("%s and was restarted (crash %d in a row, limit %d).", en, ev.Crashes, ev.Limit)
	case !ev.Stopping:
		return zh + "，已自动重启。", en + " and was restarted."
	case ev.Limit == 0:
		return zh + "。该服务器设置为崩溃后不自动重启，现已停止。",
			en + ". The server is set not to restart after a crash and has stopped."
	}
	return fmt.Sprintf("%s。已连续崩溃 %d 次，超过自动重启上限 %d 次，现已停止。修复后请在控制台启动。", zh, ev.Crashes, ev.Limit),
		fmt.Sprintf("%s. That is crash %d in a row, over the limit of %d restarts, so the server has stopped. Start it from the console once it is fixed.", en, ev.Crashes, ev.Limit)
}

func crashCause(ev ServerEvent) (zh, en string) {
	switch ev.Reason {
	case "OOMKilled":
		return "服务器内存不足，进程被终止", "The server ran out of memory and its process was killed"
	case "Completed":
		return "服务器进程自行退出（退出码 0）", "The server process exited on its own (exit code 0)"
	case v1alpha1.CrashHeapExhausted:
		return "服务器的 Java 内存不足，进程已退出", "The server process exited because Java ran out of memory"
	case v1alpha1.CrashUnresponsive:
		return "服务器停止响应", "The server stopped responding"
	case v1alpha1.CrashScratchFull:
		return "服务器根目录以外的文件超过 5 GiB 上限，进程被终止",
			"Files outside the server's root folder exceeded their limit of 5 GiB and the server process was ended"
	}
	return fmt.Sprintf("服务器进程意外退出（退出码 %d）", ev.ExitCode),
		fmt.Sprintf("The server process exited unexpectedly (exit code %d)", ev.ExitCode)
}
