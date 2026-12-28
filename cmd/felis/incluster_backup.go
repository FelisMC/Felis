package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/nodecontrol"
)

// worldBackupRoute is felis-api's own internal backup route and the ops token it accepts.
type worldBackupRoute struct {
	baseURL, token string
}

// loopbackURL reaches a listener on addr from inside its own pod.
func loopbackURL(addr string) (string, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("internal listen address %q: %w", addr, err)
	}
	return "http://" + net.JoinHostPort("127.0.0.1", port), nil
}

// backUpWorlds backs up the chosen worlds one at a time through the internal backup route.
func (c *inClusterNodeControl) backUpWorlds(ctx context.Context, req nodecontrol.Request, stage func(string), out io.Writer) error {
	task, _ := nodecontrol.CurrentTask(ctx)
	ns := c.worldNamespace()
	hc := &http.Client{Timeout: backupRequestTimeout}
	r := clusterBackupNowRun(c.cl, ns, out, out)
	r.halt = func(ctx context.Context, name string) error {
		store := api.NewPGRepo(c.db)
		scheduleErr := callOffRestarts(ctx, store, name)
		_, err := haltServer(ctx, c.cl, ns, name)
		if scheduleErr = errors.Join(scheduleErr, callOffRestarts(ctx, store, name)); scheduleErr != nil {
			fmt.Fprintf(out, "  %s: a scheduled run in progress may start it again: %v\n", name, scheduleErr)
		}
		return err
	}
	r.request = func(ctx context.Context, name string) error {
		_, err := requestBackup(ctx, hc, c.worldBackup.baseURL, c.worldBackup.token, name, "host-task:"+task.ID)
		return err
	}
	var names []string
	if s := req.Params["servers"]; s != "" {
		names = strings.Split(s, ",")
	}
	stage("backup")
	if r.run(ctx, names, req.Params["stop"] == "true") != 0 {
		return nodecontrol.Failure{Code: nodecontrol.FailureWorldsIncomplete, Err: errors.New("not every world was backed up; the log lists each server")}
	}
	return nil
}
