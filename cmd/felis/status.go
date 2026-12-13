package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/store"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// statusEnv is what the support bundle's status report reads the cluster through.
type statusEnv struct {
	cfg       *config.Config
	controlNS string
	cl        client.Client
	backups   func(ctx context.Context) (map[string]time.Time, error)
	host      string
	now       time.Time
}

func printStatus(ctx context.Context, env statusEnv, out io.Writer) {
	fmt.Fprintf(out, "felis %s on %s at %s\n", resolvedVersion(), env.host, env.now.UTC().Format("2006-01-02 15:04 UTC"))
	statusCluster(ctx, env, out)
	statusServers(ctx, env, out)
}

func statusCluster(ctx context.Context, env statusEnv, out io.Writer) {
	var nodes corev1.NodeList
	if err := env.cl.List(ctx, &nodes); err != nil {
		fmt.Fprintf(out, "cluster:  unreachable (%v)\n", err)
		return
	}
	for _, n := range nodes.Items {
		ready := "NotReady"
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				ready = "Ready"
			}
		}
		info := n.Status.NodeInfo
		fmt.Fprintf(out, "node:     %s %s, k3s %s, %s, kernel %s\n", n.Name, ready, info.KubeletVersion, info.OSImage, info.KernelVersion)
	}

	ns := env.controlNS
	var deps appsv1.DeploymentList
	var pods corev1.PodList
	err := env.cl.List(ctx, &deps, client.InNamespace(ns))
	if err == nil {
		err = env.cl.List(ctx, &pods, client.InNamespace(ns))
	}
	fmt.Fprintf(out, "\ncontrol plane (namespace %s):\n", ns)
	if err != nil {
		fmt.Fprintf(out, "  cannot list it: %v\n", err)
		return
	}
	sort.Slice(deps.Items, func(i, j int) bool { return deps.Items[i].Name < deps.Items[j].Name })
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, d := range deps.Items {
		want := int32(1)
		if d.Spec.Replicas != nil {
			want = *d.Spec.Replicas
		}
		image := "-"
		if cs := d.Spec.Template.Spec.Containers; len(cs) > 0 {
			image = shortImage(cs[0].Image)
		}
		fmt.Fprintf(tw, "  %s\t%d/%d ready\t%s\trestarts %d\n", d.Name, d.Status.ReadyReplicas, want, image, podRestarts(d.Spec.Selector, pods.Items))
	}
	tw.Flush()
}

// podRestarts adds up the container restarts of the pods selector picks (the
// API server refuses a Deployment whose selector is empty).
func podRestarts(selector *metav1.LabelSelector, pods []corev1.Pod) int32 {
	sel, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return 0
	}
	var n int32
	for _, p := range pods {
		if !sel.Matches(labels.Set(p.Labels)) {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			n += cs.RestartCount
		}
	}
	return n
}

// shortImage is an image reference without its registry and repository path,
// and with its digest cut to 12 characters.
func shortImage(ref string) string {
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	if name, digest, ok := strings.Cut(ref, "@sha256:"); ok && len(digest) > 12 {
		ref = name + "@" + digest[:12]
	}
	return ref
}

func statusServers(ctx context.Context, env statusEnv, out io.Writer) {
	ns := env.cfg.K8s.Namespace
	if ns == "" {
		ns = platform.DefaultMinecraftNamespace
	}
	var list v1alpha1.MinecraftServerList
	if err := env.cl.List(ctx, &list, client.InNamespace(ns)); err != nil {
		fmt.Fprintf(out, "\nservers (namespace %s): cannot list them: %v\n", ns, err)
		return
	}
	newest, backupErr := env.backups(ctx)
	running, online := 0, int32(0)
	for _, ms := range list.Items {
		if ms.Status.Phase == v1alpha1.PhaseRunning {
			running++
			online += ms.Status.Players.Online
		}
	}
	fmt.Fprintf(out, "\nservers (namespace %s): %d, %d running, %d players online\n", ns, len(list.Items), running, online)
	if len(list.Items) == 0 {
		return
	}
	sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Name < list.Items[j].Name })
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  NAME\tROLE\tDESIRED\tPHASE\tPLAYERS\tNEWEST WORLD BACKUP")
	for _, ms := range list.Items {
		role := ms.Labels[v1alpha1.LabelSystemRole]
		if role == "" {
			role = "-"
		}
		phase := string(ms.Status.Phase)
		if phase == "" {
			phase = "-"
		}
		players := "-"
		if ms.Status.Phase == v1alpha1.PhaseRunning {
			players = fmt.Sprintf("%d/%d", ms.Status.Players.Online, ms.Status.Players.Max)
		}
		backup := "none"
		switch at, ok := newest[ms.Name]; {
		case backupErr != nil:
			backup = "?"
		case ok:
			backup = dbbackup.Age(env.now.Sub(at)) + " ago"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\n", ms.Name, role, orDash(string(ms.Spec.DesiredState)), phase, players, backup)
	}
	tw.Flush()
	if backupErr != nil {
		fmt.Fprintf(out, "  world backups unknown: %v\n", backupErr)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// newestWorldBackups is when each server's newest world backup that a restore
// can use was taken.
func newestWorldBackups(ctx context.Context, url string) (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	drv, err := store.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer drv.Close()
	rows, err := drv.DB().QueryContext(ctx, `SELECT server_name, max(created_at) FROM world_backups
		WHERE status = 'present' AND corrupt_at IS NULL GROUP BY server_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var name string
		var at time.Time
		if err := rows.Scan(&name, &at); err != nil {
			return nil, err
		}
		out[name] = at
	}
	return out, rows.Err()
}
