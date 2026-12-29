package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"felis.lolicon.best/internal/naming"
)

var (
	stepNamesZh = map[string]string{StepCommand: "控制台命令", StepDelay: "延时", StepStart: "启动", StepStop: "停止",
		StepRestart: "重启", StepKill: "强制结束", StepBackup: "备份"}
	stepNamesEn = map[string]string{StepCommand: "Console command", StepDelay: "Delay", StepStart: "Start", StepStop: "Stop",
		StepRestart: "Restart", StepKill: "Force stop", StepBackup: "Backup"}
)

// MailFailedTasks sends the owner of each server one mail about the tasks that began to fail or were missed.
func (a *API) MailFailedTasks(ctx context.Context) error {
	due, err := a.Schedules.UnmailedFailures(ctx)
	if err != nil {
		return fmt.Errorf("list failed tasks: %w", err)
	}
	failed := map[string][]Schedule{}
	for _, s := range due {
		failed[s.Server] = append(failed[s.Server], s)
	}
	for server, tasks := range failed {
		if err := a.mailFailedTasks(ctx, server, tasks); err != nil {
			log.Printf("api: mail about failed tasks of %s: %v", server, err)
		}
	}
	return nil
}

func (a *API) mailFailedTasks(ctx context.Context, server string, tasks []Schedule) error {
	info, err := a.Cluster.GetServer(ctx, server)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	mailed := false
	if info.Notify.Problems && !naming.IsSystemServer(server) {
		retryKey := "notice:tasks:" + server
		if !a.otpLimiter().allowed(retryKey, serverNoticeRetryEvery) {
			return nil
		}
		subject, body := renderFailedTasks(info, tasks, a.panelURL())
		if mailed, err = a.sendServerNotice(ctx, server, subject, body); err != nil {
			a.otpLimiter().record(retryKey)
			return err
		}
	}
	ids := make([]int64, len(tasks))
	for i, s := range tasks {
		ids[i] = s.ID
	}
	return a.Schedules.SettleFailures(ctx, ids, mailed)
}

func taskName(s *Schedule, stepNames map[string]string) string {
	if s.Label != "" {
		return s.Label
	}
	names := make([]string, len(s.Steps))
	for i, step := range s.Steps {
		names[i] = stepNames[step.Type]
	}
	return strings.Join(names, " → ")
}

func renderFailedTasks(info *ServerInfo, tasks []Schedule, panel string) (subject, body string) {
	label := serverLabel(info.Name, info.DisplayName)
	subject = fmt.Sprintf("Felis 服务器 %s 有 %d 个计划任务执行失败 · Server %s: %d scheduled tasks failed", label, len(tasks), label, len(tasks))
	if len(tasks) == 1 {
		subject = fmt.Sprintf("Felis 服务器 %s 的计划任务「%s」执行失败 · Server %s: scheduled task %q failed",
			label, taskName(&tasks[0], stepNamesZh), label, taskName(&tasks[0], stepNamesEn))
	}
	var zh, en strings.Builder
	fmt.Fprintf(&zh, "服务器 %s：\n", label)
	fmt.Fprintf(&en, "Server %s:\n", label)
	for i := range tasks {
		s := &tasks[i]
		when := ""
		if s.LastRunAt != nil {
			when = s.LastRunAt.UTC().Format(noticeTime) + " "
		}
		zhOutcome, enOutcome := "执行失败。", "failed: "+strings.Join(strings.Fields(s.LastDetail), " ")
		if s.LastResult == ScheduleMissed {
			zhOutcome, enOutcome = "未能在计划时间后 10 分钟内执行。", "could not be run within 10 minutes of its time."
		}
		fmt.Fprintf(&zh, "· %s计划任务「%s」%s\n", when, taskName(s, stepNamesZh), zhOutcome)
		fmt.Fprintf(&en, "· %sScheduled task %q %s\n", when, taskName(s, stepNamesEn), enOutcome)
	}
	if panel != "" {
		fmt.Fprintf(&zh, "失败原因见控制台：%s/servers/%s/schedules\n", panel, info.Name)
		fmt.Fprintf(&en, "See the task in the console: %s/servers/%s/schedules\n", panel, info.Name)
	}
	zh.WriteString("任务连续失败期间不再重复发送邮件。" + noticeSettingsZh)
	en.WriteString("No further mail is sent while the task keeps failing. " + noticeSettingsEn)
	return subject, zh.String() + "\n" + en.String()
}
