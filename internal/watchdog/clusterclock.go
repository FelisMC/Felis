package watchdog

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// clockTolerance is how far ahead of the clock a recorded time may lie before it counts as wrong.
	clockTolerance = 5 * time.Minute
	// cronJobClockFor gives felis-api time to correct the CronJob itself.
	cronJobClockFor = 15 * time.Minute

	// nodeClockSpread lies between the 40 seconds a node may go without a heartbeat and maintenance.Grace.
	nodeClockSpread = 90 * time.Second
	nodeClockFor    = 5 * time.Minute
)

// DatedAhead reports whether t lies further ahead of now than the clocks of a healthy cluster differ.
func DatedAhead(t, now time.Time) bool { return t.Sub(now) > clockTolerance }

// CronJobDatedAhead reports whether cj waits for a date ahead of now, and for which: Kubernetes starts no run before the date of the last one, or of the creation.
func CronJobDatedAhead(cj *batchv1.CronJob, now time.Time) (time.Time, bool) {
	until := cj.CreationTimestamp.Time
	if last := cj.Status.LastScheduleTime; last != nil {
		until = last.Time
	}
	return until, DatedAhead(until, now)
}

// ControllersNow is now by the clock of this process or of the online controller furthest ahead, any of which may start the CronJobs.
func ControllersNow(ctx context.Context, cl client.Reader, now time.Time) (time.Time, error) {
	var nodes corev1.NodeList
	if err := cl.List(ctx, &nodes); err != nil {
		return time.Time{}, fmt.Errorf("list nodes: %w", err)
	}
	offsets, err := nodeClockOffsets(ctx, cl, nodes.Items)
	if err != nil {
		return time.Time{}, err
	}
	return controllersNow(now, nodes.Items, offsets), nil
}

func controllersNow(now time.Time, nodes []corev1.Node, offsets map[string]time.Duration) time.Time {
	var ahead time.Duration
	for i := range nodes {
		if isController(&nodes[i]) {
			ahead = max(ahead, offsets[nodes[i].Name])
		}
	}
	return now.Add(ahead)
}

func isController(n *corev1.Node) bool {
	_, ok := n.Labels[placement.LabelK8sControlPlane]
	return ok
}

// nodeClockOffsets is each online node's clock less this process's, read from the lease its kubelet renews every 10 seconds.
func nodeClockOffsets(ctx context.Context, cl client.Reader, nodes []corev1.Node) (map[string]time.Duration, error) {
	read := time.Now()
	var leases coordinationv1.LeaseList
	if err := cl.List(ctx, &leases, client.InNamespace(corev1.NamespaceNodeLease)); err != nil {
		return nil, fmt.Errorf("list node leases: %w", err)
	}
	renewed := map[string]time.Time{}
	for i := range leases.Items {
		if at := leases.Items[i].Spec.RenewTime; at != nil {
			renewed[leases.Items[i].Name] = at.Time
		}
	}
	offsets := map[string]time.Duration{}
	for i := range nodes {
		if at, ok := renewed[nodes[i].Name]; ok && placement.Online(&nodes[i]) {
			offsets[nodes[i].Name] = at.Sub(read)
		}
	}
	return offsets, nil
}

// clockFindings compares the nodes' clocks and reports CronJobs that wait for a date ahead of them.
func (c Cluster) clockFindings(ctx context.Context, nodes []corev1.Node, now time.Time) ([]Finding, error) {
	offsets, err := nodeClockOffsets(ctx, c.Client, nodes)
	if err != nil {
		return nil, err
	}
	var out []Finding
	if f := nodeClockFinding(offsets); f != nil {
		out = append(out, *f)
	}
	now = controllersNow(now, nodes, offsets)
	for _, ns := range []string{c.ControlNamespace, c.MinecraftNamespace} {
		var list batchv1.CronJobList
		if err := c.Client.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{platform.LabelName: "felis"}); err != nil {
			return nil, fmt.Errorf("list cronjobs in %s: %w", ns, err)
		}
		for i := range list.Items {
			if f := cronJobClockFinding(&list.Items[i], now); f != nil {
				out = append(out, *f)
			}
		}
	}
	return out, nil
}

func nodeClockFinding(offsets map[string]time.Duration) *Finding {
	if len(offsets) < 2 {
		return nil
	}
	names := slices.Sorted(maps.Keys(offsets))
	byOffset := func(a, b string) int { return cmp.Compare(offsets[a], offsets[b]) }
	slow, fast := slices.MinFunc(names, byOffset), slices.MaxFunc(names, byOffset)
	spread := offsets[fast] - offsets[slow]
	if spread < nodeClockSpread {
		return nil
	}
	spread = spread.Round(time.Second)
	return &Finding{
		Key: "clock/nodes", Severity: Critical, For: nodeClockFor,
		Summary:   fmt.Sprintf("节点 %s 的系统时间比节点 %s 快约 %s：归档或备份世界期间，服务器可能会被启动，造成世界数据丢失", fast, slow, spread),
		SummaryEN: fmt.Sprintf("the clock of node %s is about %s ahead of node %s: a server can be started while its world is being archived or backed up, which loses world data", fast, spread, slow),
		Hint:      fmt.Sprintf("on nodes %s and %s run timedatectl; sudo timedatectl set-ntp true (https://docs.felismc.com/en/operations/troubleshooting#clock)", fast, slow),
		HintZH:    fmt.Sprintf("在节点 %s 与 %s 上执行 timedatectl；sudo timedatectl set-ntp true（https://docs.felismc.com/operations/troubleshooting#clock）", fast, slow),
	}
}

func cronJobClockFinding(cj *batchv1.CronJob, now time.Time) *Finding {
	until, ahead := CronJobDatedAhead(cj, now)
	if !ahead || (cj.Spec.Suspend != nil && *cj.Spec.Suspend) {
		return nil
	}
	when := until.UTC().Format("2006-01-02 15:04 UTC")
	return &Finding{
		Key: "clock/cronjob/" + cj.Name, Severity: Critical, For: cronJobClockFor,
		Summary:   fmt.Sprintf("定时任务 %s 上次运行的时间记录为 %s，晚于当前系统时间：在该时间之前，此任务不会再次运行", cj.Name, when),
		SummaryEN: fmt.Sprintf("the last run of the CronJob %s is dated %s, ahead of the clock: Kubernetes starts no further run before then", cj.Name, when),
		Hint: fmt.Sprintf(`check the clock with timedatectl (https://docs.felismc.com/en/operations/troubleshooting#clock); felis-api corrects the date within 5 minutes, by hand it is sudo k3s kubectl -n %s patch cronjob %s --subresource=status --type=merge -p '{"status":{"lastScheduleTime":null,"lastSuccessfulTime":null}}'`,
			cj.Namespace, cj.Name),
		HintZH: fmt.Sprintf(`使用 timedatectl 检查系统时间（https://docs.felismc.com/operations/troubleshooting#clock）；felis-api 会在 5 分钟内更正该日期，手动更正的命令为 sudo k3s kubectl -n %s patch cronjob %s --subresource=status --type=merge -p '{"status":{"lastScheduleTime":null,"lastSuccessfulTime":null}}'`,
			cj.Namespace, cj.Name),
	}
}
