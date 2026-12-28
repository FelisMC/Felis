package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/naming"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type haltableServer struct {
	name   string
	phase  string
	system bool
	wakes  bool // a joining player starts it again after a stop
}

// haltOutcome is printed again after the TUI's alternate screen closes.
type haltOutcome struct {
	name           string
	namespace      string
	alreadyStopped bool
	system         bool  // login/lobby — halting these takes the auth front door down
	wakes          bool  // a joining player starts it again
	auditErr       error // non-nil if the accountability row could not be written
	scheduleErr    error // non-nil if a scheduled run in progress could not be called off
}

// Before initial reconciliation, use desiredState when lifecycle phase is absent.
func listServersForHalt(ctx context.Context, cl client.Client, namespace string) ([]haltableServer, error) {
	var list v1alpha1.MinecraftServerList
	if err := cl.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	out := make([]haltableServer, 0, len(list.Items))
	for i := range list.Items {
		ms := &list.Items[i]
		phase := string(ms.Status.Phase)
		if phase == "" {
			phase = string(ms.Spec.DesiredState) // not yet reconciled — show intent
		}
		out = append(out, haltableServer{
			name:   ms.Name,
			phase:  phase,
			system: isSystemServer(ms.Name),
			wakes:  joinWakes(ms),
		})
	}
	return out, nil
}

// Patch spec only; stopping an already stopped server reports a no-op.
func haltServer(ctx context.Context, cl client.Client, namespace, name string) (haltOutcome, error) {
	// A failover that ends before this call starts the server, so the state is read after it.
	if err := (&distributed.Manager{Client: cl, Namespace: namespace}).KeepStopped(ctx, name); err != nil {
		return haltOutcome{}, fmt.Errorf("keep server %q stopped after its failover: %w", name, err)
	}
	var ms v1alpha1.MinecraftServer
	if err := cl.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &ms); err != nil {
		if apierrors.IsNotFound(err) {
			return haltOutcome{}, fmt.Errorf("no MinecraftServer %q in namespace %q", name, namespace)
		}
		return haltOutcome{}, fmt.Errorf("get server %q: %w", name, err)
	}
	out := haltOutcome{name: name, namespace: namespace, system: isSystemServer(name), wakes: joinWakes(&ms)}
	if ms.Spec.DesiredState == v1alpha1.DesiredStopped {
		out.alreadyStopped = true
		return out, nil
	}
	patch := client.MergeFrom(ms.DeepCopy())
	ms.Spec.DesiredState = v1alpha1.DesiredStopped
	if err := cl.Patch(ctx, &ms, patch); err != nil {
		return haltOutcome{}, fmt.Errorf("halt server %q: %w", name, err)
	}
	return out, nil
}

// Warn before stopping system servers; recovery access still permits the operation.
func isSystemServer(name string) bool {
	return name == naming.SystemLoginServer || name == naming.SystemLobbyServer
}

const haltWakeNote = `Players who join can start it again. With the autostart policy "Owner only", set in the panel, only its owner, collaborators and admins can.`

func joinWakes(ms *v1alpha1.MinecraftServer) bool {
	policy := ms.Spec.AutostartPolicy
	return !isSystemServer(ms.Name) && (policy == v1alpha1.AutostartPublic || policy == v1alpha1.AutostartAllowlist)
}

// performHalt goes on when the database fails; accountable is the OS user who escalated to root, as attribution only.
func performHalt(ctx context.Context, cl client.Client, s ownerStore, namespace, name, accountable string) (haltOutcome, error) {
	scheduleErr := callOffRestarts(ctx, s, name)
	out, err := haltServer(ctx, cl, namespace, name)
	if err != nil {
		return haltOutcome{}, err
	}
	// A run that began between the first call and the stop would start the server again.
	out.scheduleErr = errors.Join(scheduleErr, callOffRestarts(ctx, s, name))
	out.auditErr = auditHalt(ctx, s, out, accountable)
	return out, nil
}

func callOffRestarts(ctx context.Context, s ownerStore, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return s.CallOffRestarts(ctx, name, api.StoppedByHandDetail)
}

// auditHalt records who halted what, and whether it was a no-op or a system server.
func auditHalt(ctx context.Context, s ownerStore, out haltOutcome, accountable string) error {
	blob, err := json.Marshal(map[string]any{
		"server":          out.name,
		"namespace":       out.namespace,
		"os_user":         accountable,
		"already_stopped": out.alreadyStopped,
		"system_server":   out.system,
	})
	if err != nil {
		return err
	}
	return s.Audit(ctx, api.AuditEntry{
		Actor:      accountable,
		Source:     "break-glass",
		Action:     "break_glass.halt",
		ServerName: out.name,
		Payload:    blob,
	})
}
