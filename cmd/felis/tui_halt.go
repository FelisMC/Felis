package main

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

func newHaltModel(ctx context.Context, store ownerStore, namespace, osUser string) *pickModel[haltOutcome] {
	return newPickModel(ctx, pickAction[haltOutcome]{
		title:       "Halt a server",
		description: "Sets desiredState=Stopped; the operator reconciles a graceful shutdown.",
		note: "Halting a ⚠ system server stops shared infrastructure: halting login takes " +
			"the whole auth front door down (it has no fallback).",
		working: "Halting",
		failed:  "Halt failed.",
		empty:   "No servers to halt in namespace " + namespace + ".",
		list: func(ctx context.Context, cl client.Client) ([]haltableServer, error) {
			return listServersForHalt(ctx, cl, namespace)
		},
		label: func(s haltableServer) string {
			if s.system {
				return fmt.Sprintf("%s  (%s)  ⚠ system — front door", s.name, s.phase)
			}
			return fmt.Sprintf("%s  (%s)", s.name, s.phase)
		},
		perform: func(ctx context.Context, cl client.Client, name string) (haltOutcome, error) {
			return performHalt(ctx, cl, store, namespace, name, osUser)
		},
		report: haltReport,
	})
}

func haltReport(out haltOutcome) (headline, card string) {
	headline = out.name + " is stopping."
	if out.alreadyStopped {
		headline = out.name + " was already stopped."
	}
	card = tuiLabel.Render("server    ") + out.name + "\n" + tuiLabel.Render("namespace ") + out.namespace
	if out.system {
		card += "\n\n" + tuiWarn.Render("This is a system server — the shared front door is now going down.")
	}
	if out.auditErr != nil {
		card += "\n\n" + tuiWarn.Render("Audit warning: "+out.auditErr.Error())
	}
	return headline, card
}
