package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func cmdServerMigrate(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "server-migrate: start | status | retry | abort (separate from database migrate)")
		return 2
	}
	fs := flag.NewFlagSet("server-migrate "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "stopped user server")
	target := fs.String("target-node", "", "approved target worker")
	id := fs.String("id", "", "operation id (required for retry and abort)")
	kube := fs.String("kubeconfig", "/etc/rancher/k3s/k3s.yaml", "A's local kubeconfig")
	ns := fs.String("namespace", platform.DefaultMinecraftNamespace, "world namespace")
	inPod := inClusterPod()
	cfgDefault := hostSetupConfigPath
	if inPod {
		cfgDefault = defaultSetupConfigPath
	}
	cfgPath := fs.String("config", cfgDefault, "config used to record the current owner on the safety backup")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if !inPod && os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "server-migrate requires root/sudo")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var m *distributed.Manager
	var err error
	if inPod {
		m, err = podMigrationManager(*cfgPath)
	} else {
		m, err = buildMigrationManager(ctx, *kube, *ns)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// The API refuses migration changes while a host node operation runs; so does this.
	if args[0] != "status" {
		busy := func() error { return nodeMaintenanceBusy(ctx, nodecontrol.Socket) }
		if inPod {
			busy = func() error { return hostTaskRunning(ctx) }
		}
		if err := busy(); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	op, code, err := runMigrationAction(ctx, m, args[0], *name, *target, *id, *cfgPath, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return code
	}
	if err := json.NewEncoder(stdout).Encode(op); err != nil {
		fmt.Fprintf(stderr, "felis server-migrate: encode output: %v\n", err)
		return 1
	}
	return 0
}

func buildMigrationManager(ctx context.Context, kube, ns string) (*distributed.Manager, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", kube)
	if err != nil {
		return nil, err
	}
	scheme := runtime.NewScheme()
	clientgoscheme.AddToScheme(scheme)
	v1alpha1.AddToScheme(scheme)
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, err
	}
	var nodes corev1.NodeList
	if err := cl.List(ctx, &nodes); err != nil {
		return nil, err
	}
	ctrlNode := homeController(ctx, cl, platform.DefaultControlNamespace, nodes.Items)
	if ctrlNode == "" {
		return nil, errors.New("distributed controller identity is not configured")
	}
	return &distributed.Manager{
		Client:     cl,
		Namespace:  ns,
		Controller: ctrlNode,
		Resolve:    placement.Resolve(cl, ns, ctrlNode),
	}, nil
}

// podMigrationManager builds the manager felis-api runs, from the configuration and environment of its container.
func podMigrationManager(cfgPath string) (*distributed.Manager, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		return nil, err
	}
	m, err := distributionManager(cl, cfg, os.Getenv("FELIS_IMAGE"))
	if err == nil && m == nil {
		err = errors.New("server migration needs the distributed deployment, which this installation does not run")
	}
	return m, err
}

func runMigrationAction(ctx context.Context, m *distributed.Manager, action, name, target, id, cfgPath string, stderr io.Writer) (distributed.Operation, int, error) {
	switch action {
	case "start":
		owner, err := lookupMigrationServerOwner(ctx, cfgPath, name, stderr)
		if err != nil {
			return distributed.Operation{}, 1, err
		}
		op, err := m.BeginMigration(ctx, name, target, owner)
		return op, 1, err
	case "status":
		op, err := m.Migration(ctx, name, id)
		return op, 1, err
	case "retry":
		if id == "" {
			return distributed.Operation{}, 2, errors.New("retry requires --id")
		}
		op, err := m.RetryMigration(ctx, name, id)
		return op, 1, err
	case "abort":
		if id == "" {
			return distributed.Operation{}, 2, errors.New("abort requires --id")
		}
		op, err := m.AbortMigration(ctx, name, id)
		return op, 1, err
	default:
		return distributed.Operation{}, 2, errors.New("unknown migration operation")
	}
}

func lookupMigrationServerOwner(ctx context.Context, cfgPath, name string, stderr io.Writer) (string, error) {
	host, err := config.Load(cfgPath)
	if err != nil {
		return "", err
	}
	drv, err := openPodStore(ctx, host.Database.URL, "migration", stderr)
	if err != nil {
		return "", err
	}
	defer drv.Close()
	var owner sql.NullString
	if err := drv.DB().QueryRowContext(ctx, "SELECT owner_id FROM servers WHERE name=$1 AND deleted_at IS NULL AND retire_requested_at IS NULL", name).Scan(&owner); err != nil {
		return "", err
	}
	return owner.String, nil
}

// Absent node-control permits migration; an unreachable configured service refuses admission.
func nodeMaintenanceBusy(ctx context.Context, socket string) error {
	if _, err := os.Stat(socket); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	tasks, err := nodecontrol.NewClient(socket).List(ctx)
	if err != nil {
		return fmt.Errorf("the node-control service is unavailable: %w", err)
	}
	for _, t := range tasks {
		if t.State == "running" {
			return errors.New("node maintenance is in progress; wait for it to finish")
		}
	}
	return nil
}

// Prefer FELIS_CONTROLLER_NODE for legacy worlds; otherwise require the sole labelled controller.
func homeController(ctx context.Context, cl client.Reader, controlNS string, nodes []corev1.Node) string {
	var op appsv1.Deployment
	if err := cl.Get(ctx, types.NamespacedName{Namespace: controlNS, Name: platform.SAOperator}, &op); err == nil {
		for _, c := range op.Spec.Template.Spec.Containers {
			for _, e := range c.Env {
				if e.Name == "FELIS_CONTROLLER_NODE" && e.Value != "" {
					return e.Value
				}
			}
		}
	}
	home := ""
	for _, n := range nodes {
		if n.Labels[placement.LabelRole] == placement.RoleController {
			if home != "" {
				return "" // several and none named: no guess
			}
			home = n.Name
		}
	}
	return home
}
