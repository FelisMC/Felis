package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// cmdConverge fills missing defaults while preserving customization, as a platform task in felis-api.
func cmdConverge(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("converge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	userRcon := fs.Bool("user-rcon", false, "also turn RCON on for user servers created before it was the default")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	return runInPod("felis converge", nodecontrol.Request{Action: nodecontrol.ActionConverge, ConfirmMaintenance: true,
		Params: map[string]string{"userRcon": strconv.FormatBool(*userRcon)}}, stdout, stderr)
}

// writeOutcomes prints one line per outcome and returns an error naming how many failed.
func writeOutcomes(out io.Writer, outcomes []systemServerOutcome) error {
	failed := 0
	for _, o := range outcomes {
		switch {
		case o.err != nil:
			fmt.Fprintf(out, "  - %s: ERROR %v\n", o.name, o.err)
			failed++
		case o.created:
			fmt.Fprintf(out, "  - %s: created (it was missing)\n", o.name)
		case o.updated:
			fmt.Fprintf(out, "  - %s: refreshed from the control namespace\n", o.name)
		case len(o.changes) > 0:
			fmt.Fprintf(out, "  - %s: updated (%s)\n", o.name, strings.Join(o.changes, ", "))
		default:
			fmt.Fprintf(out, "  - %s: %s\n", o.name, o.skipped)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d step(s) failed", failed)
	}
	return nil
}

// Apply idle defaults only to entirely unset user policies; preserve explicit disablement.
func convergeUserServerIdle(ctx context.Context, cl client.Client, namespace string) []systemServerOutcome {
	var list v1alpha1.MinecraftServerList
	if err := cl.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return []systemServerOutcome{{name: "user servers", err: fmt.Errorf("list servers: %w", err)}}
	}
	var out []systemServerOutcome
	for i := range list.Items {
		ms := &list.Items[i]
		if ms.Labels[v1alpha1.LabelSystemRole] != "" || ms.Spec.Idle != (v1alpha1.IdleSpec{}) {
			continue
		}
		// Re-checked on the copy each attempt reads: an idle setting the panel saved
		// meanwhile is the user's, and the default must not land over it.
		changed, err := patchOnConflictRetry(ctx, cl, ms, func() bool {
			if ms.Spec.Idle != (v1alpha1.IdleSpec{}) {
				return false
			}
			ms.Spec.Idle = v1alpha1.DefaultIdle()
			return true
		})
		if err != nil {
			out = append(out, systemServerOutcome{name: ms.Name, err: fmt.Errorf("converge %s: %w", ms.Name, err)})
			continue
		}
		if !changed {
			continue
		}
		out = append(out, systemServerOutcome{name: ms.Name, available: true, updated: true,
			changes: []string{fmt.Sprintf("spec.idle (stop after %ds empty)", v1alpha1.DefaultEmptySecondsBeforeStop)}})
	}
	return out
}

// RCON fill is opt-in because custom images may not expose the expected listener.
func convergeUserServerRcon(ctx context.Context, cl client.Client, namespace string, fill bool) []systemServerOutcome {
	var list v1alpha1.MinecraftServerList
	if err := cl.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return []systemServerOutcome{{name: "user servers", err: fmt.Errorf("list servers: %w", err)}}
	}
	var out []systemServerOutcome
	for i := range list.Items {
		ms := &list.Items[i]
		if ms.Labels[v1alpha1.LabelSystemRole] != "" || ms.Spec.Rcon != (v1alpha1.RconSpec{}) {
			continue
		}
		if !fill {
			out = append(out, systemServerOutcome{name: ms.Name, available: true,
				skipped: "no RCON (console, online count and idle stop are off); once its image serves RCON, sudo felis converge -user-rcon turns it on"})
			continue
		}
		changed, err := patchOnConflictRetry(ctx, cl, ms, func() bool {
			if ms.Spec.Rcon != (v1alpha1.RconSpec{}) {
				return false
			}
			ms.Spec.Rcon = v1alpha1.RconSpec{
				Enabled:   true,
				SecretRef: v1alpha1.SecretKeyRef{Name: naming.RconSecretName(ms.Name), Key: naming.RconSecretKey},
			}
			return true
		})
		if err != nil {
			out = append(out, systemServerOutcome{name: ms.Name, err: fmt.Errorf("converge %s: %w", ms.Name, err)})
			continue
		}
		if changed {
			out = append(out, systemServerOutcome{name: ms.Name, available: true, updated: true, changes: []string{"spec.rcon"}})
		}
	}
	return out
}
