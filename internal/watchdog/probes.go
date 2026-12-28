package watchdog

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/imagepush"
	"felis.lolicon.best/internal/maintenance"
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
	controlPlaneFor = 5 * time.Minute
	systemServerFor = 10 * time.Minute
	failedServerFor = 5 * time.Minute
	diskScanMaxAge  = 15 * time.Minute
	diskScanFor     = 10 * time.Minute
	nodeNotReadyFor = 5 * time.Minute
	nodePressureFor = 2 * time.Minute
	postgresFor     = 3 * time.Minute
	kubeAPIFor      = 5 * time.Minute
	backupFor       = 10 * time.Minute
	diskLowFor      = 15 * time.Minute
	diskCriticalFor = 5 * time.Minute
	memoryLowFor    = 15 * time.Minute
	addressFor      = 5 * time.Minute

	jobFailureWindow = 24 * time.Hour
	maxReaperAge     = 26 * time.Hour
	maxScanDBAge     = 72 * time.Hour

	diskLowRatio = 0.15
	// diskCriticalRatio is the free share of a disk below which it takes no new world backup.
	diskCriticalRatio = backup.MinFreeAfter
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
var ClusterPrefixes = []string{"deployment/", "system-server/", "server-failed/", "disk-scan/", "job-failed/", "reaper-stale", "node/", "k3s-certs/", "clock/"}

// DatabaseKeys retain alert state when the database cannot be read.
var DatabaseKeys = []string{"db-backup", "backup-corrupt", "backup-store-full", "scan-db"}

type Cluster struct {
	Client             client.Client
	ControlNamespace   string
	MinecraftNamespace string
}

// Check errors make cluster checks unknown, preserving existing alerts; unknown lists the single keys a run could not decide.
func (c Cluster) Check(ctx context.Context, now time.Time) (out []Finding, unknown []string, err error) {
	for _, d := range controlDeployments {
		f, err := c.deployment(ctx, d.name, d.impact, d.impactEN)
		if err != nil {
			return nil, nil, err
		}
		if f != nil {
			out = append(out, *f)
		}
	}
	available, want, err := c.velocityReplicas(ctx)
	if err != nil {
		return nil, nil, err
	}
	if f := velocityFinding(c.ControlNamespace, available, want); f != nil {
		out = append(out, *f)
	}

	var servers v1alpha1.MinecraftServerList
	if err := c.Client.List(ctx, &servers, client.InNamespace(c.MinecraftNamespace)); err != nil {
		return nil, nil, fmt.Errorf("list servers: %w", err)
	}
	for i := range servers.Items {
		ms := &servers.Items[i]
		if f := serverFinding(ms, c.MinecraftNamespace); f != nil {
			out = append(out, *f)
		}
		if ms.Status.Phase == v1alpha1.PhaseRunning && !ms.Status.Ready {
			unknown = append(unknown, "disk-scan/"+ms.Name)
		} else if f := diskScanFinding(ms, c.MinecraftNamespace, now); f != nil {
			out = append(out, *f)
		}
	}

	var jobs batchv1.JobList
	if err := c.Client.List(ctx, &jobs, client.InNamespace(c.MinecraftNamespace)); err != nil {
		return nil, nil, fmt.Errorf("list jobs: %w", err)
	}
	out = append(out, jobFindings(jobs.Items, now)...)

	var cj batchv1.CronJob
	switch err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.MinecraftNamespace, Name: platform.SAReaper}, &cj); {
	case apierrors.IsNotFound(err):
		// Retention disabled means no reaper is expected.
	case err != nil:
		return nil, nil, fmt.Errorf("get reaper cronjob: %w", err)
	default:
		if f := reaperFinding(&cj, now); f != nil {
			out = append(out, *f)
		}
	}

	var nodes corev1.NodeList
	if err := c.Client.List(ctx, &nodes); err != nil {
		return nil, nil, fmt.Errorf("list nodes: %w", err)
	}
	for i := range nodes.Items {
		n := &nodes.Items[i]
		found, silent := nodeFindings(n)
		out, unknown = append(out, found...), append(unknown, silent...)
		f, answered := nodeCertFinding(ctx, n, now)
		if f != nil {
			out = append(out, *f)
		} else if !answered {
			unknown = append(unknown, "k3s-certs/"+n.Name)
		}
	}
	clocks, err := c.clockFindings(ctx, nodes.Items, now)
	if err != nil {
		return nil, nil, err
	}
	out = append(out, clocks...)

	var egress networkingv1.NetworkPolicy
	switch err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.MinecraftNamespace, Name: operator.ServerEgressPolicy}, &egress); {
	case apierrors.IsNotFound(err):
		// The operator holds every server back without it and says so on each one.
	case err != nil:
		return nil, nil, fmt.Errorf("get server egress policy: %w", err)
	default:
		for i := range nodes.Items {
			if f := nodeAddressFinding(&nodes.Items[i], &egress); f != nil {
				out = append(out, *f)
			}
		}
	}
	return out, unknown, nil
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
		Hint:   "run the install command again on the controller; https://docs.felismc.com/en/operations/troubleshooting#host-address-changed",
		HintZH: "在主控主机上重新运行安装命令；https://docs.felismc.com/operations/troubleshooting#host-address-changed",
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
			HintZH:    "在主控主机上重新运行安装命令，以重新创建该组件",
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
		Hint:      fmt.Sprintf("sudo k3s kubectl -n %s get pods; sudo k3s kubectl -n %s logs deploy/%s --all-containers", c.ControlNamespace, c.ControlNamespace, name),
	}, nil
}

// velocityReplicas reads the game proxy, a DaemonSet under controller HA and a Deployment otherwise; a disabled proxy reads as 0 of 0.
func (c Cluster) velocityReplicas(ctx context.Context) (available, want int32, err error) {
	key := client.ObjectKey{Namespace: c.ControlNamespace, Name: platform.VelocityName}
	var d appsv1.Deployment
	err = c.Client.Get(ctx, key, &d)
	if err == nil {
		want = 1
		if d.Spec.Replicas != nil {
			want = *d.Spec.Replicas
		}
		return d.Status.AvailableReplicas, want, nil
	}
	if !apierrors.IsNotFound(err) {
		return 0, 0, fmt.Errorf("get deployment %s: %w", platform.VelocityName, err)
	}
	var ds appsv1.DaemonSet
	err = c.Client.Get(ctx, key, &ds)
	if apierrors.IsNotFound(err) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("get daemonset %s: %w", platform.VelocityName, err)
	}
	return ds.Status.NumberAvailable, ds.Status.DesiredNumberScheduled, nil
}

func velocityFinding(ns string, available, want int32) *Finding {
	if available >= want {
		return nil
	}
	f := &Finding{
		Key: "deployment/" + platform.VelocityName, Severity: Critical, For: controlPlaneFor,
		Summary:   fmt.Sprintf("游戏代理 %s 没有可用副本（%d/%d 可用）：玩家无法进入游戏", platform.VelocityName, available, want),
		SummaryEN: fmt.Sprintf("the game proxy %s has no available pod (%d/%d available): no player can join", platform.VelocityName, available, want),
		Hint: fmt.Sprintf("sudo k3s kubectl -n %s get pods -l app.kubernetes.io/component=velocity -o wide; sudo k3s kubectl -n %s logs -l app.kubernetes.io/component=velocity --tail 200",
			ns, ns),
	}
	if available > 0 {
		f.Severity = Warning
		f.Summary = fmt.Sprintf("游戏代理 %s 只有 %d/%d 个副本可用：从其余控制节点连入的玩家无法进入游戏", platform.VelocityName, available, want)
		f.SummaryEN = fmt.Sprintf("only %d of %d game proxy %s pods are available: players who connect through the other controllers cannot join", available, want, platform.VelocityName)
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
			Hint:      fmt.Sprintf("sudo k3s kubectl -n %s describe minecraftserver %s; https://docs.felismc.com/en/operations/troubleshooting#server-stuck-starting", ns, ms.Name),
		}
		if role == naming.SystemLoginServer {
			f.Severity = Critical
			f.Summary = fmt.Sprintf("登录空间 %s 处于 %s（应为 Running），玩家无法进服%s", ms.Name, phase, why)
			f.SummaryEN = fmt.Sprintf("login space %s is %s, not Running: players cannot join%s", ms.Name, phase, why)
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
		HintZH:    "在面板中打开该服务器的「控制台」，查看日志并排除原因后选择「重试启动」；https://docs.felismc.com/operations/troubleshooting#server-failed",
		Hint:      "open the server's Console in the panel, read its log, fix the cause, then select Retry start; https://docs.felismc.com/en/operations/troubleshooting#server-failed",
	}
}

// diskScanFinding warns once a running server has gone diskScanMaxAge without a scan, for example because its node has no room to run one.
func diskScanFinding(ms *v1alpha1.MinecraftServer, ns string, now time.Time) *Finding {
	if ms.Status.Phase != v1alpha1.PhaseRunning || ms.Status.ReadySignalAt == nil {
		return nil
	}
	last := ms.Status.ReadySignalAt.Time
	if sample, ok := v1alpha1.ServerDiskSample(ms); ok && sample.SampledAt.After(last) {
		last = sample.SampledAt
	}
	if now.Sub(last) < diskScanMaxAge {
		return nil
	}
	return &Finding{
		Key: "disk-scan/" + ms.Name, Severity: Warning, For: diskScanFor,
		Summary:   fmt.Sprintf("服务器 %s 的磁盘用量超过 15 分钟未能统计，无法核对其磁盘配额", ms.Name),
		SummaryEN: fmt.Sprintf("the disk usage of server %s has not been measured for 15 minutes, so its quota cannot be checked", ms.Name),
		Hint:      fmt.Sprintf("sudo k3s kubectl -n %s get events --field-selector reason=FailedScheduling; https://docs.felismc.com/en/guide/server-resources#disk-quota", ns),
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

// jobFindings reports each task once, by its newest failure, however many of its runs failed.
func jobFindings(jobs []batchv1.Job, now time.Time) []Finding {
	slices.SortFunc(jobs, func(a, b batchv1.Job) int { return b.CreationTimestamp.Compare(a.CreationTimestamp.Time) })
	var out []Finding
	seen := map[string]bool{}
	for i := range jobs {
		f := jobFinding(&jobs[i], now)
		if f == nil || seen[f.Key] || laterRunCompleted(&jobs[i], jobs) {
			continue
		}
		seen[f.Key] = true
		out = append(out, *f)
	}
	return out
}

// jobFinding reports a dropped live copy only when it was a scheduled or replica copy that timed out or during which saving was turned on.
func jobFinding(j *batchv1.Job, now time.Time) *Finding {
	dropped := j.Annotations[maintenance.AnnotationBackupDropped]
	background := j.Labels[backupjob.LabelReason] == backupjob.ReasonScheduled || j.Labels[backupjob.LabelReason] == backupjob.ReasonReplica
	unusable := dropped == maintenance.BackupDroppedCopyTimeout || dropped == maintenance.BackupDroppedSavingResumed
	if dropped != "" && !(background && unusable) {
		return nil
	}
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
		reason, reasonEN := "", ""
		switch {
		case dropped == maintenance.BackupDroppedCopyTimeout:
			reason, reasonEN = "：复制运行中的世界超过 5 分钟", ": copying the running world took longer than 5 minutes"
		case dropped == maintenance.BackupDroppedSavingResumed:
			reason, reasonEN = "：无法确认复制世界期间自动保存始终处于关闭状态", ": it could not be confirmed that saving stayed off while the world was being copied"
		case c.Reason != "":
			reason = " (" + c.Reason + ")"
			reasonEN = reason
		}
		return &Finding{
			Key: "job-failed/" + failedTask(j), Severity: Warning, Event: owningCronJob(j).UID == "",
			Summary:   fmt.Sprintf("%s %s 失败%s", kind, j.Name, reason),
			SummaryEN: fmt.Sprintf("%s %s failed%s", kindEN, j.Name, reasonEN),
			Hint:      fmt.Sprintf("sudo k3s kubectl -n %s logs job/%s", j.Namespace, j.Name),
		}
	}
	return nil
}

// failedTask names what j is a run of, so that an owner can ignore it across runs.
func failedTask(j *batchv1.Job) string {
	if owner := owningCronJob(j); owner.UID != "" {
		return owner.Name
	}
	server := j.Labels[backupjob.LabelServer]
	kind, _, _ := strings.Cut(j.Name, "-")
	if server == "" || (kind != "backup" && kind != "restore") {
		return j.Name
	}
	return kind + "/" + server
}

// laterRunCompleted reports whether the CronJob that owns j has completed a newer Job.
func laterRunCompleted(j *batchv1.Job, jobs []batchv1.Job) bool {
	owner := owningCronJob(j).UID
	if owner == "" {
		return false
	}
	for i := range jobs {
		later := &jobs[i]
		if owningCronJob(later).UID == owner && later.CreationTimestamp.After(j.CreationTimestamp.Time) && jobCompleted(later) {
			return true
		}
	}
	return false
}

func owningCronJob(j *batchv1.Job) metav1.OwnerReference {
	for _, o := range j.OwnerReferences {
		if o.Kind == "CronJob" {
			return o
		}
	}
	return metav1.OwnerReference{}
}

func jobCompleted(j *batchv1.Job) bool {
	return slices.ContainsFunc(j.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Type == batchv1.JobComplete && c.Status == corev1.ConditionTrue
	})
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
		Key: "reaper-stale", Severity: Warning, For: backupFor,
		Summary:   fmt.Sprintf("世界回收任务已超过 %s 没有成功运行", roundHours(now.Sub(last))),
		SummaryEN: fmt.Sprintf("the world reaper has not succeeded for %s", roundHours(now.Sub(last))),
		Hint:      fmt.Sprintf("sudo k3s kubectl -n %s get jobs; https://docs.felismc.com/en/operations/troubleshooting#world-cleanup-failed", cj.Namespace),
	}
}

// nodeFindings also returns the keys of the conditions an offline node no longer reports.
func nodeFindings(n *corev1.Node) (out []Finding, unknown []string) {
	for _, c := range n.Status.Conditions {
		pressure := c.Type == corev1.NodeDiskPressure || c.Type == corev1.NodeMemoryPressure || c.Type == corev1.NodePIDPressure
		switch {
		case c.Type == corev1.NodeReady && c.Status != corev1.ConditionTrue:
			out = append(out, Finding{
				Key: "node/" + n.Name + "/NotReady", Severity: Critical, For: nodeNotReadyFor,
				Summary:   fmt.Sprintf("节点 %s 未就绪：%s", n.Name, c.Message),
				SummaryEN: fmt.Sprintf("node %s is not Ready: %s", n.Name, c.Message),
				Hint:      fmt.Sprintf("on node %s run systemctl status %s; sudo journalctl -u %s -n 200", n.Name, k3sUnit(n), k3sUnit(n)),
				HintZH:    fmt.Sprintf("在节点 %s 上执行 systemctl status %s；sudo journalctl -u %s -n 200", n.Name, k3sUnit(n), k3sUnit(n)),
			})
		case pressure && c.Status == corev1.ConditionUnknown:
			unknown = append(unknown, "node/"+n.Name+"/"+string(c.Type))
		case pressure && c.Status == corev1.ConditionTrue:
			out = append(out, pressureFinding(n.Name, c.Type))
		}
	}
	return out, unknown
}

func pressureFinding(node string, kind corev1.NodeConditionType) Finding {
	f := Finding{Key: "node/" + node + "/" + string(kind), Severity: Critical, For: nodePressureFor}
	switch kind {
	case corev1.NodeMemoryPressure:
		f.Summary = fmt.Sprintf("节点 %s 内存不足，系统可能终止部分服务器（%s）", node, kind)
		f.SummaryEN = fmt.Sprintf("node %s is short of memory and may end some servers (%s)", node, kind)
		f.HintZH = "请停止空闲的服务器，或降低服务器的内存配置（https://docs.felismc.com/guide/server-problems#host-memory）"
		f.Hint = "stop idle servers or lower their memory (https://docs.felismc.com/en/guide/server-problems#host-memory)"
	case corev1.NodePIDPressure:
		f.Summary = fmt.Sprintf("节点 %s 的进程数接近上限，系统可能终止部分服务器（%s）", node, kind)
		f.SummaryEN = fmt.Sprintf("node %s is close to its process limit and may end some servers (%s)", node, kind)
		f.HintZH = "请停止部分服务器，并检查该节点上进程数异常的其他程序"
		f.Hint = "stop some servers and look for other programs on that node with unusually many processes"
	default:
		f.Summary = fmt.Sprintf("节点 %s 磁盘空间不足，系统可能终止部分服务器（%s）", node, kind)
		f.SummaryEN = fmt.Sprintf("node %s is short of disk space and may end some servers (%s)", node, kind)
		f.HintZH = "请释放磁盘空间（https://docs.felismc.com/operations/storage#disk-full）"
		f.Hint = "free disk space (https://docs.felismc.com/en/operations/storage#disk-full)"
	}
	return f
}

// k3sUnit is the systemd unit k3s runs under on n.
func k3sUnit(n *corev1.Node) string {
	if isController(n) {
		return "k3s"
	}
	return "k3s-agent"
}

func StateSetAside(aside string) Finding {
	return Finding{
		Key: "watchdog/state", Severity: Warning, Event: true,
		Summary:   fmt.Sprintf("平台巡检的状态文件无法读取，已移到 %s 并重新开始：仍未恢复的告警会当作新告警再发一次", aside),
		SummaryEN: fmt.Sprintf("the watchdog's state file was unreadable and was moved to %s; its alerts start over, so one still firing is mailed again as new", aside),
		Hint:      "df -h /var/lib/felis (a full disk cuts writes short)",
		HintZH:    "df -h /var/lib/felis（磁盘写满会导致文件写入不完整）",
	}
}

func KubeAPIDown(err error) Finding {
	return Finding{
		Key: "kube-api", Severity: Critical, For: kubeAPIFor,
		Summary:   "Kubernetes API 无法访问：面板、登录和所有服务器的状态都无法确认",
		SummaryEN: "the Kubernetes API is unreachable: the panel, sign-in and every server are in doubt",
		Hint:      fmt.Sprintf("systemctl status k3s; sudo journalctl -u k3s -n 200 (%v)", err),
	}
}

func PostgresDown(err error) Finding {
	ns := platform.ControlNamespace()
	return Finding{
		Key: "postgres", Severity: Critical, For: postgresFor,
		Summary:   "PostgreSQL 无法连接：登录、面板和服务器管理都会失败",
		SummaryEN: "PostgreSQL is unreachable: sign-in, the panel and server management fail",
		Hint: fmt.Sprintf("sudo k3s kubectl -n %s get pods -l app.kubernetes.io/component=%s; sudo k3s kubectl -n %s logs deploy/%s --tail=100 (%v)",
			ns, platform.ComponentPostgres, ns, platform.PostgresName, err),
	}
}

// InstalledAt is when this install's database Deployment was created; zero when the cluster cannot tell.
func (c Cluster) InstalledAt(ctx context.Context) time.Time {
	if c.Client == nil {
		return time.Time{}
	}
	var d appsv1.Deployment
	if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.ControlNamespace, Name: platform.PostgresName}, &d); err != nil {
		return time.Time{}
	}
	return d.CreationTimestamp.Time
}

// RecordedBackupFinding reports a missed daily bundle; a nil st means none is recorded.
func RecordedBackupFinding(st *dbbackup.Status, installed, now time.Time) *Finding {
	ahead := st != nil && DatedAhead(st.Daily(), now)
	if !ahead && !dbbackup.DailyMissed(st, installed, now) {
		return nil
	}
	ns := platform.ControlNamespace()
	f := &Finding{
		Key: "db-backup", Severity: Critical, For: backupFor,
		Summary:   "没有任何控制面数据库备份的记录",
		SummaryEN: "no control-plane database backup is recorded",
		Hint: fmt.Sprintf("sudo k3s kubectl -n %s get cronjob felis-db-backup; sudo k3s kubectl -n %s logs -l app.kubernetes.io/component=db-backup --tail=50 (https://docs.felismc.com/en/operations/backup#verify-bundle)",
			ns, ns),
	}
	switch {
	case st == nil:
	case ahead:
		when := st.Daily().UTC().Format("2006-01-02 15:04 UTC")
		f.For = dbbackup.StaleAfter
		f.Summary = fmt.Sprintf("最新的每日控制面数据库备份所记录的时间为 %s，晚于当前系统时间，此后没有新的每日备份", when)
		f.SummaryEN = fmt.Sprintf("the newest daily control-plane database backup is dated %s, ahead of the clock, and none has been made since", when)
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

// OffsiteFinding warns when no clean sync has completed within offsite.StaleAfter.
func OffsiteFinding(statusFile string, now time.Time) *Finding {
	hint := fmt.Sprintf("the Web panel's off-site copy card shows the last error; sudo k3s kubectl -n %s logs -l app.kubernetes.io/component=offsite --tail=100 (https://docs.felismc.com/en/operations/troubleshooting#offsite-stopped)",
		platform.ControlNamespace())
	hintZH := fmt.Sprintf("面板的异地副本卡片显示最近一次错误；sudo k3s kubectl -n %s logs -l app.kubernetes.io/component=offsite --tail=100（https://docs.felismc.com/operations/troubleshooting#offsite-stopped）",
		platform.ControlNamespace())
	st, err := offsite.ReadStatus(statusFile)
	if err != nil {
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   fmt.Sprintf("无法读取异地副本状态 %s", statusFile),
			SummaryEN: fmt.Sprintf("cannot read the off-site copy status %s: %v", statusFile, err),
			Hint:      hint,
			HintZH:    hintZH,
		}
	}
	if st != nil && st.KeyMismatch {
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   "异地副本已停止：桶里的对象是用另一把密钥加密的，本机不往桶里写入也不清理任何对象（" + st.LastError + "）",
			SummaryEN: "the off-site copy has stopped: the bucket's objects are sealed with another key, and this host writes and prunes nothing there (" + st.LastError + ")",
			Hint:      "check the key on the Web panel's off-site copy card, then enter the key the bucket was written with (https://docs.felismc.com/en/operations/offsite#offsite-key)",
			HintZH:    "在面板的异地副本卡片中检查密钥，并填写写入该存储桶时使用的密钥（https://docs.felismc.com/operations/offsite#offsite-key）",
		}
	}
	if st != nil && st.Displaced && st.Writer != nil {
		return &Finding{
			Key: "offsite", Severity: Warning, For: backupFor,
			Summary:   fmt.Sprintf("异地副本已停止：主机 %s（id %s）接管了异地副本的存储桶，本机不再往桶里写入", st.Writer.Host, st.Writer.HostID),
			SummaryEN: fmt.Sprintf("the off-site copy has stopped: %s took the bucket over, and this host copies nothing there any more", st.Writer),
			Hint:      "if that host is a rehearsal machine, take the bucket back on the Web panel's off-site copy card (https://docs.felismc.com/en/operations/offsite#take-over)",
			HintZH:    "该主机仅用于演练时，请在面板的异地副本卡片中重新接管存储桶（https://docs.felismc.com/operations/offsite#take-over）",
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
			Summary:   "本机是从另一台主机的备份建起来的，不往异地副本的存储桶写入：" + who,
			SummaryEN: "this host was built from another host's backup and copies nothing into the off-site bucket: " + whoEN,
			Hint:      "once this host replaces that one for good, take the bucket over on the Web panel's off-site copy card (https://docs.felismc.com/en/operations/offsite#take-over)",
			HintZH:    "本机正式取代该主机后，请在面板的异地副本卡片中接管存储桶（https://docs.felismc.com/operations/offsite#take-over）",
		}
	}
	ahead := st != nil && DatedAhead(st.LastSuccess, now)
	if st != nil && !ahead && now.Sub(st.LastSuccess) <= offsite.StaleAfter {
		return nil
	}
	f := &Finding{
		Key: "offsite", Severity: Warning, For: offsite.StaleAfter,
		Summary:   "异地副本从未成功同步过，世界归档、数据库备份、用户镜像与上传的整合包只在本机",
		SummaryEN: "the off-site copy has never completed; world archives, database bundles, user images and uploaded modpacks exist on this machine only",
		Hint:      hint,
		HintZH:    hintZH,
	}
	switch {
	case ahead:
		when := st.LastSuccess.UTC().Format("2006-01-02 15:04 UTC")
		f.Summary = fmt.Sprintf("异地副本上次成功同步的时间记录为 %s，晚于当前系统时间，此后没有新的成功同步", when)
		f.SummaryEN = fmt.Sprintf("the last completed off-site copy is dated %s, ahead of the clock, and none has completed since", when)
	case st != nil && !st.LastSuccess.IsZero():
		age := roundHours(now.Sub(st.LastSuccess))
		f.For = backupFor
		f.Summary = fmt.Sprintf("异地副本已有 %s 没有成功同步", age)
		f.SummaryEN = fmt.Sprintf("the off-site copy last completed %s ago", age)
	}
	if st != nil && st.LastError != "" {
		f.Summary += "（最近一次错误：" + st.LastError + "）"
		f.SummaryEN += " (last error: " + st.LastError + ")"
	}
	return f
}

func scanDBHint() string {
	return fmt.Sprintf("sudo k3s kubectl -n %s get jobs -l app.kubernetes.io/component=build-tools; refresh now with `sudo felis mirror-build-tools` (https://docs.felismc.com/en/operations/troubleshooting#build-pods-not-starting)",
		platform.ControlNamespace())
}

func scanDBHintZH() string {
	return fmt.Sprintf("sudo k3s kubectl -n %s get jobs -l app.kubernetes.io/component=build-tools；执行 `sudo felis mirror-build-tools` 可立即刷新（https://docs.felismc.com/operations/troubleshooting#build-pods-not-starting）",
		platform.ControlNamespace())
}

// ScanDBFinding warns when tool refreshes are older than maxScanDBAge.
func ScanDBFinding(statusFile string, now time.Time) *Finding {
	st, err := imagepush.ReadMirrorStatus(statusFile)
	if err != nil {
		return &Finding{
			Key: "scan-db", Severity: Warning, For: backupFor,
			Summary:   fmt.Sprintf("无法读取构建工具镜像状态 %s", statusFile),
			SummaryEN: fmt.Sprintf("cannot read the build tools status %s: %v", statusFile, err),
			Hint:      scanDBHint(),
			HintZH:    scanDBHintZH(),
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
			Hint:      scanDBHint(),
			HintZH:    scanDBHintZH(),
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
		Hint:      scanDBHint(),
		HintZH:    scanDBHintZH(),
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

type DiskUsage struct {
	Path      string `json:"path"`
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
	// Inodes is zero on a filesystem without a fixed number of them.
	Inodes     uint64 `json:"-"`
	InodesFree uint64 `json:"-"`
}

type MemoryUsage struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
}

// HostUsage holds the disk and memory figures of the node a run measured, in bytes.
type HostUsage struct {
	At     time.Time    `json:"at"`
	Disks  []DiskUsage  `json:"disks"`
	Memory *MemoryUsage `json:"memory,omitempty"`
}

func MeasureHost(diskPaths []string, meminfo string, now time.Time) HostUsage {
	return HostUsage{At: now, Disks: diskUsages(diskPaths), Memory: memoryUsage(meminfo)}
}

// diskUsages deduplicates filesystems and skips nonexistent paths; an entry "path=name" is measured at path and reported as name.
func diskUsages(paths []string) []DiskUsage {
	var out []DiskUsage
	seen := map[uint64]bool{}
	for _, entry := range paths {
		p, name, renamed := strings.Cut(entry, "=")
		if !renamed {
			name = p
		}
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
		blockSize := uint64(fs.Bsize)
		d := DiskUsage{Path: name, Total: fs.Blocks * blockSize, Available: fs.Bavail * blockSize, Inodes: fs.Files, InodesFree: fs.Ffree}
		if !slices.ContainsFunc(out, d.sameDisk) {
			out = append(out, d)
		}
	}
	return out
}

// sameDisk recognizes a container's overlay root and a volume on the disk below it, whose device numbers differ.
func (d DiskUsage) sameDisk(o DiskUsage) bool {
	apart := max(d.Available, o.Available) - min(d.Available, o.Available)
	return d.Total == o.Total && apart <= d.Total/1000
}

func DiskFindings(paths []string) []Finding {
	var out []Finding
	for _, d := range diskUsages(paths) {
		if f := diskSpaceFinding(d); f != nil {
			out = append(out, *f)
		}
		if f := diskInodesFinding(d); f != nil {
			out = append(out, *f)
		}
	}
	return out
}

func diskSpaceFinding(d DiskUsage) *Finding {
	free := float64(d.Available) / float64(d.Total)
	if free >= diskLowRatio {
		return nil
	}
	avail := offsite.HumanBytes(int64(d.Available))
	f := &Finding{
		Key: "disk/" + d.Path, Severity: Warning, For: diskLowFor,
		Summary:   fmt.Sprintf("%s 所在磁盘只剩 %.1f%%（%s）", d.Path, free*100, avail),
		SummaryEN: fmt.Sprintf("the filesystem holding %s is %.1f%% free (%s)", d.Path, free*100, avail),
		Hint:      "https://docs.felismc.com/en/operations/storage#disk-full",
	}
	if free < diskCriticalRatio {
		f.Severity, f.For = Critical, diskCriticalFor
		f.Summary += "：若世界备份保存在该文件系统，则无法创建新的备份；低于 5% 时系统会停止游戏服务器以保护主机"
		f.SummaryEN += ": if the world backups are on this filesystem, new ones are refused; below 5% the system stops game servers to protect the host"
	}
	return f
}

func diskInodesFinding(d DiskUsage) *Finding {
	if d.Inodes == 0 {
		return nil
	}
	free := float64(d.InodesFree) / float64(d.Inodes)
	if free >= diskLowRatio {
		return nil
	}
	f := &Finding{
		Key: "disk/inodes:" + d.Path, Severity: Warning, For: diskLowFor,
		Summary:   fmt.Sprintf("%s 所在磁盘的 inode 只剩 %.1f%%（%d 个）", d.Path, free*100, d.InodesFree),
		SummaryEN: fmt.Sprintf("the filesystem holding %s has %.1f%% of its inodes free (%d)", d.Path, free*100, d.InodesFree),
		Hint:      "df -i shows the inodes, each file uses one; https://docs.felismc.com/en/operations/storage#disk-full",
		HintZH:    "df -i 可查看 inode 用量，每个文件占用一个；https://docs.felismc.com/operations/storage#disk-full",
	}
	if free < diskCriticalRatio {
		f.Severity, f.For = Critical, diskCriticalFor
		f.Summary += "：耗尽后，即使仍有剩余空间也无法创建任何文件"
		f.SummaryEN += ": once none is left, no file can be created although there is free space"
	}
	return f
}

// memoryUsage is nil when the /proc/meminfo file is unreadable.
func memoryUsage(meminfo string) *MemoryUsage {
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
	if vals["MemTotal"] == 0 {
		return nil
	}
	return &MemoryUsage{Total: vals["MemTotal"], Available: vals["MemAvailable"]}
}

func MemoryFinding(meminfo string) *Finding {
	m := memoryUsage(meminfo)
	if m == nil || float64(m.Available)/float64(m.Total) >= memoryLowRatio {
		return nil
	}
	avail, total := offsite.HumanBytes(int64(m.Available)), offsite.HumanBytes(int64(m.Total))
	return &Finding{
		Key: "memory", Severity: Warning, For: memoryLowFor,
		Summary:   fmt.Sprintf("主机可用内存只剩 %s / %s：有 OOM 风险", avail, total),
		SummaryEN: fmt.Sprintf("host memory available is %s of %s: processes risk being OOM-killed", avail, total),
		Hint:      "PostgreSQL, the control plane, the registry and game servers share this node; stop idle servers or lower their memory",
		HintZH:    "PostgreSQL、控制面、镜像仓库与游戏服务器共用本节点的内存；请停止空闲的服务器，或降低服务器的内存配置",
	}
}

func roundHours(d time.Duration) string {
	return strings.TrimSuffix(d.Round(time.Hour).String(), "0m0s")
}
