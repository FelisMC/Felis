package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"felis.lolicon.best/internal/distributed"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// cmdControllerWatch frees the cluster services and replicated volumes of a controller that lost power, from the felis-controller-watch DaemonSet.
func cmdControllerWatch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("controller-watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	node := os.Getenv("FELIS_NODE_NAME")
	if node == "" {
		fmt.Fprintln(stderr, "controller-watch: FELIS_NODE_NAME is not set")
		return 2
	}
	cfg, err := hostRESTConfig()
	if err != nil {
		fmt.Fprintln(stderr, "controller-watch:", err)
		return 1
	}
	cfg.Timeout = 10 * time.Second
	cl, err := client.New(cfg, client.Options{})
	if err != nil {
		fmt.Fprintln(stderr, "controller-watch:", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintln(stdout, "controller-watch running on", node)
	watch := &distributed.ControllerWatch{Client: cl, Self: node, Answers: distributed.AnswersTCP}
	watch.Run(ctx)
	return 0
}
