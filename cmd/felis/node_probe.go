package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// A trusted probe runs with the same server labels and security context before node admission.
func cmdNodeProbe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("node-probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "", "listen and print observed source addresses (admission only)")
	var open, closed multiFlag
	fs.Var(&open, "open", "required reachable host:port")
	fs.Var(&closed, "closed", "required blocked host:port")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *listen != "" {
		l, err := net.Listen("tcp", *listen)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			<-ctx.Done()
			_ = l.Close()
		}()
		for {
			c, err := l.Accept()
			if err != nil {
				stop()
				<-done
				if ctx.Err() != nil {
					return 0
				}
				fmt.Fprintln(stderr, err)
				return 1
			}
			fmt.Fprintln(stdout, "felis-probe-source", c.RemoteAddr().String())
			_, _ = c.Write([]byte("felis-probe\n"))
			_ = c.Close()
		}
	}
	if err := waitCtx(ctx, 3*time.Second); err != nil {
		fmt.Fprintln(stderr, "node-probe:", err)
		return 1
	}
	for _, check := range []struct {
		addresses []string
		wantOpen  bool
	}{{open, true}, {closed, false}} {
		for _, addr := range check.addresses {
			c, err := dialWithTimeout(ctx, addr, 2*time.Second)
			if c != nil {
				_ = c.Close()
			}
			if ctx.Err() != nil {
				fmt.Fprintln(stderr, "node-probe:", ctx.Err())
				return 1
			}
			if (err == nil) != check.wantOpen {
				fmt.Fprintf(stderr, "node-probe: %s open=%t, expected %t\n", addr, err == nil, check.wantOpen)
				return 1
			}
		}
	}
	return 0
}
