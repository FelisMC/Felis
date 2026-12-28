package main

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

func newBackupModel(ctx context.Context, namespace, osUser string) *pickModel[backupNowOutcome] {
	return newPickModel(ctx, pickAction[backupNowOutcome]{
		title:       "Back up a world now",
		description: "Snapshots a server's world through the live felis-api.",
		note: "A stopped world is archived as it is. A running one is archived live: the game " +
			"stops saving while its world is copied, then saves again; players stay on. The backup " +
			"counts as a manual one: a server that already holds its limit of them (5 by default) loses the oldest one.",
		working: "Requesting backup of",
		failed:  "Backup could not be started.",
		empty:   "No servers to back up in namespace " + namespace + ".",
		list: func(ctx context.Context, cl client.Client) ([]haltableServer, error) {
			servers, err := listServersForHalt(ctx, cl, namespace)
			return backupPickable(servers), err
		},
		label: func(s haltableServer) string { return fmt.Sprintf("%s  (%s)", s.name, s.phase) },
		perform: func(ctx context.Context, _ client.Client, name string) (backupNowOutcome, error) {
			return performBackupNow(ctx, name, osUser)
		},
		report: backupReport,
	})
}

func backupReport(out backupNowOutcome) (headline, card string) {
	return out.name + " backup started.",
		tuiLabel.Render("server ") + out.name + "\n" +
			tuiLabel.Render("status ") + out.status + "\n\n" +
			tuiHint.Render("A one-shot Job writes the archive asynchronously; it appears in the panel's "+
				"backups list when finished.")
}
