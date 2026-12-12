package watchdog

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/imagepush"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/operator"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Finding durations allow transient rollouts and restarts to recover before alerting.
const (
	controlPlaneFor   = 5 * time.Minute
	systemServerFor   = 10 * time.Minute
	failedServerFor   = 5 * time.Minute
	nodeNotReadyFor   = 5 * time.Minute
	nodePressureFor   = 2 * time.Minute
	postgresFor       = 3 * time.Minute
	kubeAPIFor        = 5 * time.Minute
	backupFor         = 10 * time.Minute
	diskLowFor        = 15 * time.Minute
	diskCriticalFor   = 5 * time.Minute
	memoryLowFor      = 15 * time.Minute
	watchdogFailedFor = 10 * time.Minute

	jobFailureWindow = 24 * time.Hour
	// Allow the daily backup interval plus timer jitter and a margin.
	maxBackupAge = 26 * time.Hour
	maxReaperAge = 26 * time.Hour
	// maxScanDBAge bounds the age of vulnerability data used by scans.
	maxScanDBAge = 72 * time.Hour

	diskLowRatio      = 0.15
	diskCriticalRatio = 0.05
	memoryLowRatio    = 0.10
)

var controlDeployments = []struct {
	name, impact, impactEN string
}{
	{platform.PostgresName, "数据库不可用：登录、面板和服务器管理都会失败", "the control-plane database is down: sign-in, the panel and server management fail"},
	{platform.SAAPI, "面板、登录验证和内部接口都不可用", "the panel, sign-in and the internal API are down"},
	{platform.SAOperator, "服务器无法启动、停止或更新状态", "no server can start, stop or report status"},
	{"registry", "游戏镜像拉取和构建都会失败", "game image pulls and builds fail"},
}

// ClusterPrefixes retain alert state when the Kubernetes API cannot be reached.
var ClusterPrefixes = []string{"deployment/", "system-server/", "server-failed/", "job-failed/", "reaper-stale", "node/", "k3s-certs/"}

const velocityName = "felis-velocity"

type Cluster struct {
	Client             client.Client
	ControlNamespace   string
	MinecraftNamespace string
}

// Check errors make cluster checks unknown, preserving existing alerts.
func (c Cluster) Check(ctx context.Context, now time.Time) ([]Finding, error) {
	var out []Finding
	for _, d := range controlDeployments {
		f, err := c.deployment(ctx, d.name, d.impact, d.impactEN)
		if err != nil {
			return nil, err
		}
		if f != nil {
			out = append(out, *f)
		}
	}
	available, want, err := c.velocityReplicas(ctx)
	if err != nil {
		return nil, err
	}
	if f := velocityFinding(c.ControlNamespace, available, want); f != nil {
		out = append(out, *f)
	}

	var servers v1alpha1.MinecraftServerList
	if err := c.Client.List(ctx, &servers, client.InNamespace(c.MinecraftNamespace)); err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	for i := range servers.Items {
		if f := serverFinding(&servers.Items[i], c.MinecraftNamespace); f != nil {
			out = append(out, *f)
		}
	}

	var jobs batchv1.JobList
	if err := c.Client.List(ctx, &jobs, client.InNamespace(c.MinecraftNamespace)); err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	for i := range jobs.Items {
		if f := jobFinding(&jobs.Items[i], now); f != nil {
			out = append(out, *f)
		}
	}

	var cj batchv1.CronJob
	switch err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.MinecraftNamespace, Name: platform.SAReaper}, &cj); {
	case apierrors.IsNotFound(err):
		// Retention disabled means no reaper is expected.
	case err != nil:
		return nil, fmt.Errorf("get reaper cronjob: %w", err)
	default:
		if f := reaperFinding(&cj, now); f != nil {
			out = append(out, *f)
		}
	}

	var nodes corev1.NodeList
	if err := c.Client.List(ctx, &nodes); err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	for i := range nodes.Items {
		out = append(out, nodeFindings(&nodes.Items[i])...)
		if f := nodeCertFinding(ctx, &nodes.Items[i], now); f != nil {
			out = append(out, *f)
		}
	}

	var egress networkingv1.NetworkPolicy
	switch err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.MinecraftNamespace, Name: operator.ServerEgressPolicy}, &egress); {
	case apierrors.IsNotFound(err):
		// The operator holds every server back without it and says so on each one.
	case err != nil:
		return nil, fmt.Errorf("get server egress policy: %w", err)
	default:
		for i := range nodes.Items {
			if f := nodeAddressFinding(&nodes.Items[i], &egress); f != nil {
				out = append(out, *f)
			}
		}
	}
	return out, nil
}

func nodeAddressFinding(n *corev1.Node, egress *networkingv1.NetworkPolicy) *Finding {
	addrs := operator.AdmittedNodeAddresses(egress, n)
	if len(addrs) == 0 {
		return nil
	}
	list := strings.Join(addrs, ", ")
	return &Finding{
		Key: "node/" + n.Name + "/address", Severity: Critical, For: addressFor,
		Summary: fmt.Sprintf("网络策略 %s 没有拒绝节点 %s 自身的地址 %s，新的服务器暂不启动：节点地址已变化，或节点在安装命令最后一次运行之后才加入",
			operator.ServerEgressPolicy, n.Name, list),
		SummaryEN: fmt.Sprintf("the network policy %s does not deny node %s its own address %s, so servers are held back from starting: the node's address changed, or the node joined after the install command last ran",
			operator.ServerEgressPolicy, n.Name, list),
		Hint: "run the install command again on the controller; https://docs.felismc.com/en/operations/troubleshooting#host-address-changed",
	}
}

func (c Cluster) deployment(ctx context.Context, name, impact, impactEN string) (*Finding, error) {
	var d appsv1.Deployment
	err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.ControlNamespace, Name: name}, &d)
	if apierrors.IsNotFound(err) {
		return &Finding{
			Key: "deployment/" + name, Severity: Critical, For: controlPlaneFor,
			Summary:   fmt.Sprintf("控制面组件 %s 不存在：%s", name, impact),
			SummaryEN: fmt.Sprintf("control-plane Deployment %s is missing: %s", name, impactEN),
			Hint:      "run the install command again on the controller to recreate it",
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get deployment %s: %w", name, err)
	}
	if d.Status.AvailableReplicas > 0 {
		return nil, nil
	}
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	return &Finding{
		Key: "deployment/" + name, Severity: Critical, For: controlPlaneFor,
		Summary:   fmt.Sprintf("控制面组件 %s 没有可用副本（%d/%d 就绪）：%s", name, d.Status.ReadyReplicas, want, impact),
		SummaryEN: fmt.Sprintf("control-plane Deployment %s has no available replica (%d/%d ready): %s", name, d.Status.ReadyReplicas, want, impactEN),
		Hint:      fmt.Sprintf("kubectl -n %s get pods; kubectl -n %s logs deploy/%s --all-containers", c.ControlNamespace, c.ControlNamespace, name),
	}, nil
}

// velocityReplicas reads the game proxy, a DaemonSet under controller HA and a Deployment otherwise; a disabled proxy reads as 0 of 0.
func (c Cluster) velocityReplicas(ctx context.Context) (available, want int32, err error) {
	key := client.ObjectKey{Namespace: c.ControlNamespace, Name: velocityName}
	var d appsv1.Deployment
	if err := c.Client.Get(ctx, key, &d); err == nil {
		want = 1
		if d.Spec.Replicas != nil {
			want = *d.Spec.Replicas
		}
		return d.Status.AvailableReplicas, want, nil
	} else if !apierrors.IsNotFound(err) {
		return 0, 0, fmt.Errorf("get deployment %s: %w", velocityName, err)
	}
	var ds appsv1.DaemonSet
	if err := c.Client.Get(ctx, key, &ds); apierrors.IsNotFound(err) {
		return 0, 0, nil
	} else if err != nil {
		return 0, 0, fmt.Errorf("get daemonset %s: %w", velocityName, err)
	}
	return ds.Status.NumberAvailable, ds.Status.DesiredNumberScheduled, nil
}

func velocityFinding(ns string, available, want int32) *Finding {
	if available >= want {
		return nil
	}
	f := &Finding{
		Key: "deployment/" + velocityName, Severity: Critical, For: controlPlaneFor,
		Summary:   fmt.Sprintf("游戏代理 %s 没有可用副本（%d/%d 可用）：玩家无法进入游戏", velocityName, available, want),
		SummaryEN: fmt.Sprintf("the game proxy %s has no available pod (%d/%d available): no player can join", velocityName, available, want),
		Hint: fmt.Sprintf("kubectl -n %s get pods -l app.kubernetes.io/component=velocity -o wide; kubectl -n %s logs -l app.kubernetes.io/component=velocity --tail 200",
			ns, ns),
	}
	if available > 0 {
		f.Severity = Warning
		f.Summary = fmt.Sprintf("游戏代理 %s 只有 %d/%d 个副本可用：从其余控制节点连入的玩家无法进入游戏", velocityName, available, want)
		f.SummaryEN = fmt.Sprintf("only %d of %d game proxy %s pods are available: players who connect through the other controllers cannot join", available, want, velocityName)
	}
	return f
}

// Alert on stopped system servers and failed user servers, not ordinary user stops or starts.
func serverFinding(ms *v1alpha1.MinecraftServer, ns string) *Finding {
	phase := ms.Status.Phase
	if phase == "" {
		phase = v1alpha1.PhaseUnknown
	}
	why := failureMessage(ms)
	if role := ms.Labels[v1alpha1.LabelSystemRole]; role != "" {
		if ms.Spec.DesiredState != v1alpha1.DesiredRunning || phase == v1alpha1.PhaseRunning {
			return nil
		}
		f := &Finding{
			Key: "system-server/" + ms.Name, Severity: Warning, For: systemServerFor,
			Summary:   fmt.Sprintf("系统服务器 %s 处于 %s（应为 Running）%s", ms.Name, phase, why),
			SummaryEN: fmt.Sprintf("system server %s is %s, not Running%s", ms.Name, phase, why),
			Hint:      fmt.Sprintf("kubectl -n %s describe minecraftserver %s; https://docs.felismc.com/en/operations/troubleshooting#server-stuck-starting", ns, ms.Name),
		}
		if role == naming.SystemLoginServer {
			f.Severity = Critical
			f.Summary = fmt.Sprintf("登录门 %s 处于 %s（应为 Running），玩家无法进服%s", ms.Name, phase, why)
			f.SummaryEN = fmt.Sprintf("login gate %s is %s, not Running: players cannot join%s", ms.Name, phase, why)
		}
		return f
	}
	if phase != v1alpha1.PhaseFailed {
		return nil
	}
	return &Finding{
		Key: "server-failed/" + ms.Name, Severity: Warning, For: failedServerFor,
		Summary:   fmt.Sprintf("服务器 %s 启动失败（Failed）%s", ms.Name, why),
		SummaryEN: fmt.Sprintf("server %s is Failed%s", ms.Name, why),
		Hint:      fmt.Sprintf("kubectl -n %s describe minecraftserver %s; https://docs.felismc.com/en/operations/troubleshooting#server-failed", ns, ms.Name),
	}
}

func failureMessage(ms *v1alpha1.MinecraftServer) string {
	for _, c := range ms.Status.Conditions {
		if c.Status == metav1.ConditionFalse && c.Message != "" {
			return ": " + c.Message
		}
	}
	return ""
}

func jobFinding(j *batchv1.Job, now time.Time) *Finding {
	for _, c := range j.Status.Conditions {
		if c.Type != batchv1.JobFailed || c.Status != corev1.ConditionTrue {
			continue
		}
		if now.Sub(c.LastTransitionTime.Time) > jobFailureWindow {
			return nil
		}
		kind, kindEN := "任务", "Job"
		switch {
		case strings.HasPrefix(j.Name, "backup-"):
			kind, kindEN = "世界备份任务", "world backup Job"
		case strings.HasPrefix(j.Name, "restore-"):
			kind, kindEN = "世界恢复任务", "world restore Job"
		case strings.HasPrefix(j.Name, platform.SAReaper+"-"):
			kind, kindEN = "世界回收任务", "world reaper Job"
		}
		reason := ""
		if c.Reason != "" {
			reason = " (" + c.Reason + ")"
		}
		return &Finding{
			Key: "job-failed/" + j.Name, Severity: Warning, Event: true,
			Summary:   fmt.Sprintf("%s %s 失败%s", kind, j.Name, reason),
			SummaryEN: fmt.Sprintf("%s %s failed%s", kindEN, j.Name, reason),
			Hint:      fmt.Sprintf("kubectl -n %s logs job/%s", j.Namespace, j.Name),
		}
	}
	return nil
}

func reaperFinding(cj *batchv1.CronJob, now time.Time) *Finding {
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
		return nil
	}
	last := cj.CreationTimestamp.Time
	if cj.Status.LastSuccessfulTime != nil {
		last = cj.Status.LastSuccessfulTime.Time
	}
	if now.Sub(last) <= maxReaperAge {
		return nil
	}
	return &Finding{
		Key: "reaper-stale", Severity: Warning,
		Summary:   fmt.Sprintf("世界回收任务已超过 %s 没有成功运行", roundHours(now.Sub(last))),
		SummaryEN: fmt.Sprintf("the world reaper has not succeeded for %s", roundHours(now.Sub(last))),
		Hint:      fmt.Sprintf("kubectl -n %s get jobs; https://docs.felismc.com/en/operations/troubleshooting#world-cleanup-failed", cj.Namespace),
	}
}

func nodeFindings(n *corev1.Node) []Finding {
	var out []Finding
	for _, c := range n.Status.Conditions {
		switch {
		case c.Type == corev1.NodeReady && c.Status != corev1.ConditionTrue:
			out = append(out, Finding{
				Key: "node/" + n.Name + "/NotReady", Severity: Critical, For: nodeNotReadyFor,
				Summary:   fmt.Sprintf("节点 %s 未就绪：%s", n.Name, c.Message),
				SummaryEN: fmt.Sprintf("node %s is not Ready: %s", n.Name, c.Message),
				Hint:      "systemctl status k3s; journalctl -u k3s -n 200",
			})
		case c.Type != corev1.NodeReady && c.Status == corev1.ConditionTrue &&
			(c.Type == corev1.NodeDiskPressure || c.Type == corev1.NodeMemoryPressure || c.Type == corev1.NodePIDPressure):
			out = append(out, Finding{
				Key: "node/" + n.Name + "/" + string(c.Type), Severity: Critical, For: nodePressureFor,
				Summary:   fmt.Sprintf("节点 %s 报告 %s，kubelet 正在驱逐 Pod", n.Name, c.Type),
				SummaryEN: fmt.Sprintf("node %s reports %s: the kubelet is evicting pods", n.Name, c.Type),
				Hint:      "https://docs.felismc.com/en/operations/storage#disk-full",
			})
		}
	}
	return out
}

// WatchdogFailed alerts only after repeated watchdog failures, when other checks cannot run.
func WatchdogFailed(detail string) Finding {
	return Finding{
		Key: "watchdog/run", Severity: Critical, For: watchdogFailedFor,
		Summary:   "平台巡检本身运行失败，其他检查都没有执行，出了别的问题也不会有告警：" + detail,
		SummaryEN: "the platform watchdog itself fails, so no other check runs and nothing else is mailed: " + detail,
		Hint:      "journalctl -u felis-node-control -n 50; sudo felis watchdog -dry-run (https://docs.felismc.com/en/operations/monitoring#watchdog-failures)",
	}
}

func StateSetAside(aside string) Finding {
	return Finding{
		Key: "watchdog/state", Severity: Warning, Event: true,
		Summary:   fmt.Sprintf("平台巡检的状态文件无法读取，已移到 %s 并重新开始：仍未恢复的告警会当作新告警再发一次", aside),
		SummaryEN: fmt.Sprintf("the watchdog's state file was unreadable and was moved to %s; its alerts start over, so one still firing is mailed again as new", aside),
		Hint:      "df -h /var/lib/felis (a full disk cuts writes short)",
	}
}

func KubeAPIDown(err error) Finding {
	return Finding{
		Key: "kube-api", Severity: Critical, For: kubeAPIFor,
		Summary:   "Kubernetes API 无法访问：面板、登录和所有服务器的状态都无法确认",
		SummaryEN: "the Kubernetes API is unreachable: the panel, sign-in and every server are in doubt",
		Hint:      fmt.Sprintf("systemctl status k3s; journalctl -u k3s -n 200 (%v)", err),
	}
}

func PostgresDown(err error) Finding {
	ns := platform.DefaultControlNamespace
	return Finding{
		Key: "postgres", Severity: Critical, For: postgresFor,
		Summary:   "PostgreSQL 无法连接：登录、面板和服务器管理都会失败",
		SummaryEN: "PostgreSQL is unreachable: sign-in, the panel and server management fail",
		Hint: fmt.Sprintf("k3s kubectl -n %s get pods -l app.kubernetes.io/component=%s; k3s kubectl -n %s logs deploy/%s --tail=100 (%v)",
			ns, platform.ComponentPostgres, ns, platform.PostgresName, err),
	}
}

// BackupFinding measures age from daily bundles and server-export health from the newest bundle.
func BackupFinding(dir string, now time.Time) *Finding {
	bundles, err := dbbackup.List(dir)
	if err != nil {
		return &Finding{
			Key: "db-backup", Severity: Critical, For: backupFor,
			Summary:   fmt.Sprintf("无法读取数据库备份目录 %s", dir),
			SummaryEN: fmt.Sprintf("cannot read the database backup directory %s: %v", dir, err),
			Hint:      "https://docs.felismc.com/en/operations/troubleshooting#backup-failures",
		}
	}
	daily, ok := dbbackup.Newest(bundles, dbbackup.LabelDaily)
	if ok && now.Sub(daily.Created) <= maxBackupAge {
		return serversFinding(bundles[0])
	}
	f := &Finding{
		Key: "db-backup", Severity: Critical, For: backupFor,
		Summary:   fmt.Sprintf("%s 里没有任何控制面数据库备份", dir),
		SummaryEN: fmt.Sprintf("no control-plane database backup in %s", dir),
		Hint:      "journalctl -u felis-node-control -n 50; once fixed, run it now with `sudo felis db backup -label daily` (https://docs.felismc.com/en/operations/troubleshooting#database-backup-overdue)",
	}
	switch {
	case ok:
		age := roundHours(now.Sub(daily.Created))
		f.Summary = fmt.Sprintf("最新的每日控制面数据库备份已是 %s 前（%s）", age, daily.Name)
		f.SummaryEN = fmt.Sprintf("the newest daily control-plane database backup is %s old (%s)", age, daily.Name)
	case len(bundles) > 0:
		f.Summary = fmt.Sprintf("%s 里没有每日定时的控制面数据库备份", dir)
		f.SummaryEN = fmt.Sprintf("no daily control-plane database backup in %s", dir)
	}
	if len(bundles) > 0 && bundles[0].Label != dbbackup.LabelDaily {
		f.Summary += fmt.Sprintf("；更新的 %s 来自手动或其他任务，定时任务修好之前它会一天天变旧", bundles[0].Name)
		f.SummaryEN += fmt.Sprintf("; the newer %s came from a manual run or another job and ages while the timer stays broken", bundles[0].Name)
	}
	return f
}

// RecordedBackupFinding measures the daily bundle's age from the status the backup Job records, for bundles on a volume this run does not mount; st is nil when none is recorded.
func RecordedBackupFinding(st *dbbackup.Status, now time.Time) *Finding {
	if st != nil && now.Sub(st.Daily()) <= maxBackupAge {
		return nil
	}
	ns := platform.DefaultControlNamespace
	f := &Finding{
		Key: "db-backup", Severity: Critical, For: backupFor,
		Summary:   "没有任何控制面数据库备份的记录",
		SummaryEN: "no control-plane database backup is recorded",
		Hint: fmt.Sprintf("kubectl -n %s get cronjob felis-db-backup; kubectl -n %s logs -l app.kubernetes.io/component=db-backup --tail=50 (https://docs.felismc.com/en/operations/backup#verify-bundle)",
			ns, ns),
	}
	switch {
	case st == nil:
	case !st.Daily().IsZero():
		age := roundHours(now.Sub(st.Daily()))
		f.Summary = fmt.Sprintf("最新的每日控制面数据库备份已是 %s 前", age)
		f.SummaryEN = fmt.Sprintf("the newest daily control-plane database backup is %s old", age)
	default:
		f.Summary = fmt.Sprintf("没有每日定时的控制面数据库备份，最新的 %s 来自手动或其他任务", st.Name)
		f.SummaryEN = fmt.Sprintf("no daily control-plane database backup is recorded; the newest, %s, came from a manual run or another job", st.Name)
	}
	return f
}

// Report failed server exports; intentional -no-servers bundles are exempt.
func serversFinding(b dbbackup.Bundle) *Finding {
	f, err := os.Open(b.Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	m, err := dbbackup.ReadManifest(f)
	if err != nil || m.ServersError == "" {
		return nil
	}
	return &Finding{
		Key: "db-backup-servers", Severity: Warning, For: backupFor,
		Summary:   fmt.Sprintf("最新的控制面数据库备份 %s 缺少 MinecraftServer 对象（%s）：用它恢复能找回数据库，但集群里不会有任何服务器", b.Name, m.ServersError),
		SummaryEN: fmt.Sprintf("the newest control-plane database backup %s lacks the MinecraftServer objects (%s): a restore from it brings back the database but no servers", b.Name, m.ServersError),
		Hint:      "k3s kubectl get minecraftservers -A; once the cluster answers, take one now with `sudo felis db backup` (https://docs.felismc.com/en/operations/backup#database-backups)",
	}
}

// OffsiteFinding warns when no clean sync has completed within offsite.StaleAfter.
func OffsiteFinding(statusFile string, now time.Time) *Finding {
	const hint = "the Web panel's off-site copy card shows the last error; kubectl -n felis logs -l app.kubernetes.io/component=offsite --tail=100 (https://docs.felismc.com/en/operations/troubleshooting#offsite-stopped)"
	st, err := offsite.ReadStatus(statusFile)
	if err != nil {
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   fmt.Sprintf("无法读取异地备份状态 %s", statusFile),
			SummaryEN: fmt.Sprintf("cannot read the off-site copy status %s: %v", statusFile, err),
			Hint:      hint,
		}
	}
	if st != nil && st.KeyMismatch {
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   "异地备份已停止：桶里的对象是用另一把密钥加密的，本机不往桶里写入也不清理任何对象（" + st.LastError + "）",
			SummaryEN: "the off-site copy has stopped: the bucket's objects are sealed with another key, and this host writes and prunes nothing there (" + st.LastError + ")",
			Hint:      "check the key on the Web panel's off-site copy card, then enter the key the bucket was written with (https://docs.felismc.com/en/operations/backup#offsite-key)",
		}
	}
	if st != nil && st.Displaced && st.Writer != nil {
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   fmt.Sprintf("异地备份已停止：主机 %s（id %s）接管了异地备份桶，本机不再往桶里写入", st.Writer.Host, st.Writer.HostID),
			SummaryEN: fmt.Sprintf("the off-site copy has stopped: %s took the bucket over, and this host copies nothing there any more", st.Writer),
			Hint:      "if that host is a rehearsal machine, take the bucket back on the Web panel's off-site copy card (https://docs.felismc.com/en/operations/backup#take-over)",
		}
	}
	if st != nil && st.Standby {
		who, whoEN := "桶里有别的主机写入的副本，但没有记录是哪台主机", "the bucket holds another host's copies and names no host writing it"
		if w := st.Writer; w != nil {
			age := roundHours(max(now.Sub(w.At), 0))
			who = fmt.Sprintf("主机 %s（id %s）在 %s 前写入过这个桶", w.Host, w.HostID, age)
			whoEN = fmt.Sprintf("%s wrote it %s ago", w, age)
		}
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   "本机是从另一台主机的备份建起来的，不往异地备份桶写入：" + who,
			SummaryEN: "this host was built from another host's backup and copies nothing into the off-site bucket: " + whoEN,
			Hint:      "once this host replaces that one for good, take the bucket over on the Web panel's off-site copy card (https://docs.felismc.com/en/operations/backup#take-over)",
		}
	}
	if st != nil && !st.LastSuccess.IsZero() && now.Sub(st.LastSuccess) <= offsite.StaleAfter {
		return nil
	}
	f := &Finding{
		Key: "offsite", Severity: Warning, For: backupFor,
		Summary:   "异地备份从未成功同步过，世界归档、数据库备份、用户镜像与上传的整合包只在本机",
		SummaryEN: "the off-site copy has never completed; world archives, database bundles, user images and uploaded modpacks exist on this machine only",
		Hint:      hint,
	}
	if st != nil && !st.LastSuccess.IsZero() {
		age := roundHours(now.Sub(st.LastSuccess))
		f.Summary = fmt.Sprintf("异地备份已有 %s 没有成功同步", age)
		f.SummaryEN = fmt.Sprintf("the off-site copy last completed %s ago", age)
	}
	if st != nil && st.LastError != "" {
		f.Summary += "（最近一次错误：" + st.LastError + "）"
		f.SummaryEN += " (last error: " + st.LastError + ")"
	}
	return f
}

const scanDBHint = "k3s kubectl -n felis get jobs -l app.kubernetes.io/component=build-tools; refresh now with `sudo felis mirror-build-tools` (https://docs.felismc.com/en/operations/troubleshooting#build-pods-not-starting)"

// ScanDBFinding warns when tool refreshes are older than maxScanDBAge.
func ScanDBFinding(statusFile string, now time.Time) *Finding {
	st, err := imagepush.ReadMirrorStatus(statusFile)
	if err != nil {
		return &Finding{
			Key: "scan-db", Severity: Warning, For: backupFor,
			Summary:   fmt.Sprintf("无法读取构建工具镜像状态 %s", statusFile),
			SummaryEN: fmt.Sprintf("cannot read the build tools status %s: %v", statusFile, err),
			Hint:      scanDBHint,
		}
	}
	return scanDBFinding(st, now)
}

// BuildToolsFinding judges the vulnerability DB by the build-tools CronJob's last success when no status file is kept.
func (c Cluster) BuildToolsFinding(ctx context.Context, now time.Time) *Finding {
	var cj batchv1.CronJob
	err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.ControlNamespace, Name: platform.BuildToolsCronJobName}, &cj)
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return &Finding{
			Key: "scan-db", Severity: Warning, For: backupFor,
			Summary:   "无法读取构建工具定时任务 " + platform.BuildToolsCronJobName,
			SummaryEN: fmt.Sprintf("cannot read the %s CronJob: %v", platform.BuildToolsCronJobName, err),
			Hint:      scanDBHint,
		}
	case cj.Spec.Suspend != nil && *cj.Spec.Suspend:
		return nil
	}
	st := &imagepush.MirrorStatus{}
	if cj.Status.LastSuccessfulTime != nil {
		st.LastSuccess = cj.Status.LastSuccessfulTime.Time
	} else if now.Sub(cj.CreationTimestamp.Time) <= maxScanDBAge {
		return nil
	}
	return scanDBFinding(st, now)
}

func scanDBFinding(st *imagepush.MirrorStatus, now time.Time) *Finding {
	if st != nil && !st.LastSuccess.IsZero() && now.Sub(st.LastSuccess) <= maxScanDBAge {
		return nil
	}
	f := &Finding{
		Key: "scan-db", Severity: Warning, For: backupFor,
		Summary:   "漏洞库从未复制进内置 registry，构建的漏洞扫描无法运行",
		SummaryEN: "the vulnerability DB was never copied into the registry; build scans cannot run",
		Hint:      scanDBHint,
	}
	if st != nil && !st.LastSuccess.IsZero() {
		age := roundHours(now.Sub(st.LastSuccess))
		f.Summary = fmt.Sprintf("漏洞库已有 %s 没有刷新，构建扫描用的是过期数据", age)
		f.SummaryEN = fmt.Sprintf("the vulnerability DB was last refreshed %s ago; build scans use stale advisories", age)
	}
	if st != nil && st.LastError != "" {
		f.Summary += "（最近一次错误：" + st.LastError + "）"
		f.SummaryEN += " (last error: " + st.LastError + ")"
	}
	return f
}

// DiskFindings deduplicates filesystems and skips nonexistent paths.
func DiskFindings(paths []string) []Finding {
	var out []Finding
	seen := map[uint64]bool{}
	for _, p := range paths {
		var st syscall.Stat_t
		if err := syscall.Stat(p, &st); err != nil {
			continue
		}
		dev := uint64(st.Dev) // int32 on darwin
		if seen[dev] {
			continue
		}
		seen[dev] = true
		var fs syscall.Statfs_t
		if err := syscall.Statfs(p, &fs); err != nil || fs.Blocks == 0 {
			continue
		}
		free := float64(fs.Bavail) / float64(fs.Blocks)
		bsize := uint64(fs.Bsize) // uint32 on darwin
		avail := humanBytes(uint64(fs.Bavail) * bsize)
		switch {
		case free < diskCriticalRatio:
			out = append(out, Finding{
				Key: "disk/" + p, Severity: Critical, For: diskCriticalFor,
				Summary:   fmt.Sprintf("%s 所在磁盘只剩 %.1f%%（%s）：kubelet 即将驱逐游戏服务器", p, free*100, avail),
				SummaryEN: fmt.Sprintf("the filesystem holding %s is %.1f%% free (%s): the kubelet is about to evict game servers", p, free*100, avail),
				Hint:      "https://docs.felismc.com/en/operations/storage#disk-full",
			})
		case free < diskLowRatio:
			out = append(out, Finding{
				Key: "disk/" + p, Severity: Warning, For: diskLowFor,
				Summary:   fmt.Sprintf("%s 所在磁盘只剩 %.1f%%（%s）", p, free*100, avail),
				SummaryEN: fmt.Sprintf("the filesystem holding %s is %.1f%% free (%s)", p, free*100, avail),
				Hint:      "https://docs.felismc.com/en/operations/storage#disk-full",
			})
		}
	}
	return out
}

// MemoryFinding skips unreadable /proc/meminfo files.
func MemoryFinding(meminfo string) *Finding {
	f, err := os.Open(meminfo)
	if err != nil {
		return nil
	}
	defer f.Close()
	vals := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
			vals[strings.TrimSuffix(fields[0], ":")] = v * 1024
		}
	}
	total, avail := vals["MemTotal"], vals["MemAvailable"]
	if total == 0 || float64(avail)/float64(total) >= memoryLowRatio {
		return nil
	}
	return &Finding{
		Key: "memory", Severity: Warning, For: memoryLowFor,
		Summary:   fmt.Sprintf("主机可用内存只剩 %s / %s：有 OOM 风险", humanBytes(avail), humanBytes(total)),
		SummaryEN: fmt.Sprintf("host memory available is %s of %s: processes risk being OOM-killed", humanBytes(avail), humanBytes(total)),
		Hint:      "PostgreSQL, the control plane, the registry and game servers share this node; stop idle servers or lower their memory",
	}
}

func roundHours(d time.Duration) string {
	return strings.TrimSuffix(d.Round(time.Hour).String(), "0m0s")
}

func humanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
