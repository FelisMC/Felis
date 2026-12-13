package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/store"
	"github.com/jackc/pgx/v5/pgconn"
)

// cmdMigrate applies pending migrations; the chart's felis-db-backup-pre-upgrade hook snapshots the database before it runs.
func cmdMigrate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	fs.Bool("no-backup", true, "ignored; nano compose files pass it")
	waitTimeout := fs.Duration("wait", 90*time.Second, "max time to wait for PostgreSQL to accept connections during startup")
	jobsRole := fs.String("jobs-role", "", "database role the backup and reaper Jobs log in as; after migrating, its privileges are reset to the tables those Jobs use")
	// The "up" verb precedes any flags: Go's flag.Parse stops at the first non-flag token, so the verb is pulled off the front before the rest is parsed.
	if len(args) == 0 || args[0] != "up" {
		fmt.Fprintln(stderr, "usage: felis migrate up [-config path]")
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis migrate: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	drv, err := openDatabaseWithWait(ctx, cfg.Database.URL, *waitTimeout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "felis migrate: open database: %v\n", err)
		return 1
	}
	defer drv.Close()

	migrations, err := store.LoadMigrations()
	if err != nil {
		fmt.Fprintf(stderr, "felis migrate: load migrations: %v\n", err)
		return 1
	}

	applied, err := store.Up(ctx, drv, migrations)
	if err != nil {
		fmt.Fprintf(stderr, "felis migrate: %v\n", err)
		return 1
	}
	if len(applied) == 0 {
		fmt.Fprintln(stdout, "felis migrate: database already up to date")
	} else {
		fmt.Fprintf(stdout, "felis migrate: applied %d migration(s): %v\n", len(applied), applied)
	}
	if *jobsRole != "" {
		if err := store.GrantJobsRole(ctx, drv.DB(), *jobsRole); err != nil {
			fmt.Fprintf(stderr, "felis migrate: grant the jobs role: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "felis migrate: role %s holds only the privileges the backup and reaper Jobs use\n", *jobsRole)
	}
	return 0
}

// Reject unknown applied migrations and, unless allowPending, pending embedded migrations.
func openStore(ctx context.Context, url string, allowPending bool) (*store.PostgresDriver, error) {
	drv, err := store.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	return checkSchema(ctx, drv, allowPending)
}

// Retry initial database dials while startup NetworkPolicy rules converge.
var (
	podDBWindow   = time.Minute
	podDBInterval = time.Second
)

// openPodStore is openStore for felis-api and the reaper and backup Jobs, whose first
// dial comes milliseconds after their pod starts.
func openPodStore(ctx context.Context, url, prog string, stderr io.Writer) (*store.PostgresDriver, error) {
	drv, err := store.OpenRetrying(ctx, url, podDBWindow, podDBInterval, func(err error) {
		fmt.Fprintf(stderr, "felis %s: %v; retrying (a pod that has just started waits for the network policy to admit it)\n", prog, err)
	})
	if err != nil {
		return nil, err
	}
	return checkSchema(ctx, drv, false)
}

// checkSchema closes drv and fails when its schema is not the one this build was
// written against (see openStore).
func checkSchema(ctx context.Context, drv *store.PostgresDriver, allowPending bool) (*store.PostgresDriver, error) {
	s, err := store.ReadSchema(ctx, drv)
	if err == nil {
		err = s.Err()
		if allowPending {
			err = s.Newer()
		}
	}
	if err != nil {
		drv.Close()
		return nil, err
	}
	return drv, nil
}

func isTransientDBStartupError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57P03" {
		// 57P03 = cannot_connect_now (PostgreSQL is still starting up).
		return true
	}
	return false
}

var (
	migrateOpenStore  = store.Open
	migrateRetryDelay = 2 * time.Second
)

func openDatabaseWithWait(ctx context.Context, dbURL string, maxWait time.Duration, log io.Writer) (*store.PostgresDriver, error) {
	deadline := time.Now().Add(maxWait)
	announced := false
	for {
		drv, err := migrateOpenStore(ctx, dbURL)
		if err == nil {
			return drv, nil
		}
		if maxWait <= 0 || !isTransientDBStartupError(err) || time.Now().After(deadline) {
			return nil, err
		}
		if !announced && log != nil {
			fmt.Fprintln(log, "felis migrate: waiting for database to become ready...")
			announced = true
		}
		if waitErr := waitCtx(ctx, migrateRetryDelay); waitErr != nil {
			return nil, waitErr
		}
	}
}
