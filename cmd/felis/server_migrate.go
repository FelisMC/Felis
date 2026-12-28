package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
)

func cmdServerMigrate(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: felis server-migrate start|status|retry|abort [flags]; <verb> -h lists the flags"
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if wantsHelp(args[:1]) {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	fs := flag.NewFlagSet("server-migrate "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "stopped user server")
	target := fs.String("target-node", "", "approved target worker")
	id := fs.String("id", "", "operation id (required for retry and abort)")
	cfgPath := fs.String("config", defaultSetupConfigPath, "config used to record the current owner on the safety backup")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if err := migrationArgsError(args[0], *name, *target, *id, fs.NArg()); err != nil {
		fmt.Fprintf(stderr, "felis server-migrate %s: %v\n", args[0], err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := podMigrationManager(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// The API refuses migration changes while a platform task runs; so does this.
	if args[0] != "status" {
		if err := hostTaskRunning(ctx); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	op, err := runMigrationAction(ctx, m, args[0], *name, *target, *id, *cfgPath, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(op); err != nil {
		fmt.Fprintf(stderr, "felis server-migrate: encode output: %v\n", err)
		return 1
	}
	return 0
}

// migrationArgsError says what a migration command lacks; extra counts its positional arguments, which it never takes.
func migrationArgsError(action, name, target, id string, extra int) error {
	switch action {
	case "start":
		if name == "" || target == "" || extra > 0 {
			return errors.New("name the server and the target node: sudo felis server-migrate start -name <server> -target-node <node>")
		}
	case "status":
		if name == "" || extra > 0 {
			return errors.New("name the server: sudo felis server-migrate status -name <server>")
		}
	case "retry", "abort":
		if name == "" || extra > 0 {
			return fmt.Errorf("name the server and the operation: sudo felis server-migrate %s -name <server> -id <id>", action)
		}
		if id == "" {
			return fmt.Errorf("give the operation with -id <id>; sudo felis server-migrate status -name %s shows it", name)
		}
	default:
		return errors.New("unknown verb; use start, status, retry or abort")
	}
	return nil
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
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("server migration needs multi-node mode: join a worker, then run the install command again on the controller " +
			"(https://docs.felismc.com/en/guide/distributed#add-workers)")
	}
	return m, nil
}

func runMigrationAction(ctx context.Context, m *distributed.Manager, action, name, target, id, cfgPath string, stderr io.Writer) (distributed.Operation, error) {
	if action == "status" {
		return m.Migration(ctx, name, id)
	}
	return changeMigration(ctx, m, action, name, target, id, cfgPath, stderr)
}

func changeMigration(ctx context.Context, m *distributed.Manager, action, name, target, id, cfgPath string, stderr io.Writer) (distributed.Operation, error) {
	host, err := config.Load(cfgPath)
	if err != nil {
		return distributed.Operation{}, err
	}
	drv, err := openPodStore(ctx, host.Database.URL, "migration", stderr)
	if err != nil {
		return distributed.Operation{}, err
	}
	defer drv.Close()
	repo := api.NewPGRepo(drv.DB())

	var op distributed.Operation
	details := map[string]string{}
	auditAction := "server.migrate"
	switch action {
	case "start":
		details["target_node"] = target
		op, err = startMigration(ctx, m, repo, name, target)
	case "retry":
		auditAction = "server.migrate.retry"
		op, err = retryMigration(ctx, m, repo, name, id)
	case "abort":
		auditAction = "server.migrate.abort"
		op, err = m.AbortMigration(ctx, name, id)
	default:
		err = errors.New("unknown migration operation")
	}
	if err != nil {
		return distributed.Operation{}, err
	}
	details["migration"] = op.ID
	if err := auditMigration(ctx, repo, auditAction, name, details); err != nil {
		fmt.Fprintf(stderr, "felis server-migrate: warning: the audit row was not written: %v\n", err)
	}
	return op, nil
}

func startMigration(ctx context.Context, m *distributed.Manager, repo *api.PGRepo, name, target string) (distributed.Operation, error) {
	owner, err := movableServerOwner(ctx, repo, name)
	if err != nil {
		return distributed.Operation{}, err
	}
	return m.BeginMigration(ctx, name, target, owner)
}

func retryMigration(ctx context.Context, m *distributed.Manager, repo *api.PGRepo, name, id string) (distributed.Operation, error) {
	if _, err := movableServerOwner(ctx, repo, name); err != nil {
		return distributed.Operation{}, err
	}
	return m.RetryMigration(ctx, name, id)
}

// movableServerOwner refuses a server that felis-api would not move either.
func movableServerOwner(ctx context.Context, repo *api.PGRepo, name string) (string, error) {
	rec, err := repo.ServerByName(ctx, name)
	if errors.Is(err, api.ErrNotFound) || (err == nil && (rec.Retire != nil || rec.RemovalStarted)) {
		return "", fmt.Errorf("no server named %q, or it is being deleted", name)
	}
	if err != nil {
		return "", err
	}
	return rec.OwnerID, nil
}

func auditMigration(ctx context.Context, repo *api.PGRepo, action, server string, details map[string]string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	payload, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return repo.Audit(ctx, api.AuditEntry{Actor: "command-line", Source: "command-line", Action: action, ServerName: server, Payload: payload})
}
