package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"felis.lolicon.best/internal/nodecontrol"
)

// podInternalURL is felis-api's internal listener as its own container reaches it.
const podInternalURL = "http://127.0.0.1:8081"

const podTaskPoll = 2 * time.Second

func inClusterPod() bool { return os.Getenv("KUBERNETES_SERVICE_HOST") != "" }

// podTasks hands a host task to the felis-api process this command runs beside, so it shares the panel's task slot.
type podTasks struct {
	hc      *http.Client
	baseURL string
	token   string
	poll    time.Duration
}

func podOpsToken() (string, error) {
	token := os.Getenv("FELIS_OPS_TOKEN")
	if token == "" {
		return "", errors.New("FELIS_OPS_TOKEN is not set; run this through the felis command on the controller host, which runs it in the felis-api container")
	}
	return token, nil
}

func newPodTasks() (*podTasks, error) {
	token, err := podOpsToken()
	if err != nil {
		return nil, err
	}
	return &podTasks{hc: &http.Client{Timeout: 30 * time.Second}, baseURL: podInternalURL, token: token, poll: podTaskPoll}, nil
}

func (p *podTasks) call(ctx context.Context, method string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+"/api/v1/internal/host-tasks", rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.hc.Do(req)
	if err != nil {
		return fmt.Errorf("reach felis-api: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&e)
		if e.Error.Message != "" {
			return fmt.Errorf("felis-api: %s", e.Error.Message)
		}
		return fmt.Errorf("felis-api returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}

func (p *podTasks) list(ctx context.Context) ([]nodecontrol.Task, error) {
	var body struct {
		Tasks []nodecontrol.Task `json:"tasks"`
	}
	err := p.call(ctx, http.MethodGet, nil, &body)
	return body.Tasks, err
}

// run starts req, waits for it, prints its log and returns the exit code of its outcome.
func (p *podTasks) run(ctx context.Context, prog string, req nodecontrol.Request, stdout, stderr io.Writer) int {
	var task nodecontrol.Task
	if err := p.call(ctx, http.MethodPost, req, &task); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: felis-api runs this as task %s, which the panel also lists.\n", prog, task.ID)
	for task.State == nodecontrol.TaskStateRunning {
		select {
		case <-ctx.Done():
			fmt.Fprintf(stderr, "%s: stopped waiting; task %s goes on in felis-api\n", prog, task.ID)
			return 1
		case <-time.After(p.poll):
		}
		tasks, err := p.list(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", prog, err)
			continue
		}
		for _, t := range tasks {
			if t.ID == task.ID {
				task = t
			}
		}
	}
	fmt.Fprint(stdout, task.Log)
	if task.State != nodecontrol.TaskStateSucceeded {
		fmt.Fprintf(stderr, "%s: %s\n", prog, task.Error)
		return 1
	}
	return 0
}

// runInPod runs one task from the command line inside the cluster.
func runInPod(prog string, req nodecontrol.Request, stdout, stderr io.Writer) int {
	p, err := newPodTasks()
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", prog, err)
		return 1
	}
	ctx, cancel := signalTimeout(nodecontrol.Timeout(req.Action))
	defer cancel()
	return p.run(ctx, prog, req, stdout, stderr)
}

const failoverSteps = "To bring its user servers back on another node, open Platform settings -> Distributed -> Cluster nodes in the panel and select Fail over.\n" +
	"This restores their latest backups; progress after the backup is lost."

// nodeInPod runs the node operations felis-api carries out itself; the controller host's felis command covers the rest.
func nodeInPod(args []string, stdout, stderr io.Writer) int {
	if args[0] == "join" {
		fmt.Fprintln(stderr, "felis node join: run this on the worker host, after installing the worker software there; "+
			"on the controller, sudo felis node token creates its token and prints both commands")
		return 2
	}
	fs := flag.NewFlagSet("node "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "node name")
	yes := fs.Bool("yes", false, "fence without asking")
	if err := fs.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	if (args[0] == "approve" || args[0] == "fence") && (*name == "" || fs.NArg() > 0) {
		fmt.Fprintf(stderr, "felis node %s: name one node with -name <node>\n", args[0])
		return 2
	}
	switch args[0] {
	case "approve":
		// The request validator wants an SSH target, which approving inside the cluster never uses.
		return runInPod("felis node approve", nodecontrol.Request{Action: nodecontrol.ActionApprove, Name: *name, SSHTarget: *name, ConfirmMaintenance: true}, stdout, stderr)
	case "fence":
		if !*yes {
			fmt.Fprintf(stdout, "Fencing %s takes it out of service and releases its pods. User servers stay bound to it.\n%s\n"+
				"Fail over fences the node by itself, so it does not need this command first.\n"+
				"Nothing was changed. To apply: sudo felis node fence -yes -name %s\n", *name, failoverSteps, *name)
			return 0
		}
		code := runInPod("felis node fence", nodecontrol.Request{Action: nodecontrol.ActionFence, Name: *name, ConfirmMaintenance: true}, stdout, stderr)
		if code == 0 {
			fmt.Fprintln(stdout, failoverSteps)
		}
		return code
	}
	fmt.Fprintln(stderr, "felis node: this cluster offers list, token, allow-peer, revoke-peer, allow-controller, revoke-controller, "+
		"approve -name <node> and fence [-yes] -name <node>")
	return 2
}

// hostTaskRunning reports a running task that holds server starts and world maintenance, as the panel's guard does.
func hostTaskRunning(ctx context.Context) error {
	p, err := newPodTasks()
	if err != nil {
		return err
	}
	tasks, err := p.list(ctx)
	if err != nil {
		return fmt.Errorf("felis-api cannot report its host tasks: %w", err)
	}
	for _, t := range tasks {
		if t.State == nodecontrol.TaskStateRunning && nodecontrol.Blocking(t.Request.Action) {
			return errors.New("node maintenance is in progress; wait for it to finish")
		}
	}
	return nil
}
