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
		return nil, errors.New("server migration needs the distributed deployment, which this installation does not run")
	}
	return m, nil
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
