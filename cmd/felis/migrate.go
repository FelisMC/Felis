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
	"path/filepath"
	"sync"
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
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis migrate: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	drv, err := openThroughRotation(cfg, *cfgPath, func(url string) (*store.PostgresDriver, error) {
		return openDatabaseWithWait(ctx, url, *waitTimeout, stderr)
	})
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

// openThroughRotation opens the database with felis.toml's URL, or with the one a cut password rotation left beside it when PostgreSQL refuses the first.
func openThroughRotation(cfg *config.Config, cfgPath string, open func(url string) (*store.PostgresDriver, error)) (*store.PostgresDriver, error) {
	drv, err := open(cfg.Database.URL)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "28P01" { // invalid_password
		return drv, err
	}
	next, readErr := os.ReadFile(filepath.Join(filepath.Dir(cfgPath), pendingDBURLKey))
	if readErr != nil {
		return nil, err
	}
	drv, nextErr := open(string(next))
	if nextErr != nil {
		return nil, errors.Join(err, nextErr)
	}
	cfg.Database.URL = string(next)
	return drv, nil
}

// openStore refuses a schema with unknown or pending migrations.
func openStore(ctx context.Context, url string) (*store.PostgresDriver, error) {
	drv, err := store.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	return checkSchema(ctx, drv, store.Schema.Err)
}

// openStoreBeforeMigration accepts pending migrations and refuses unknown ones.
func openStoreBeforeMigration(ctx context.Context, url string, stderr io.Writer) (*store.PostgresDriver, error) {
	var once sync.Once
	drv, err := store.OpenRetrying(ctx, url, podDBWindow, podDBInterval, func(err error) {
		once.Do(func() {
			fmt.Fprintf(stderr, "felis setup: the database did not answer (%v); trying again for up to a minute\n", err)
		})
	})
	if err != nil {
		return nil, err
	}
	return checkSchema(ctx, drv, store.Schema.Newer)
}

// Retry initial database dials while startup NetworkPolicy rules converge.
const (
	podDBWindow   = time.Minute
	podDBInterval = time.Second
	// The two tries of a scheduled Job together cover the ten minutes the chart gives PostgreSQL to start.
	podStoreWindow = 5 * time.Minute
)

// dialPodStore retries the first dial, which comes milliseconds after the pod starts.
func dialPodStore(ctx context.Context, url, prog string, stderr io.Writer) (*store.PostgresDriver, error) {
	return dialPodStoreWithin(ctx, url, prog, podDBWindow, stderr)
}

func dialPodStoreWithin(ctx context.Context, url, prog string, window time.Duration, stderr io.Writer) (*store.PostgresDriver, error) {
	return store.OpenRetrying(ctx, url, window, podDBInterval, func(err error) {
		fmt.Fprintf(stderr, "felis %s: %v; retrying (a pod that has just started waits for the network policy to admit it)\n", prog, err)
	})
}

// openPodStore waits until the database answers and felis-api has migrated it.
func openPodStore(ctx context.Context, url, prog string, stderr io.Writer) (*store.PostgresDriver, error) {
	deadline := time.Now().Add(podStoreWindow)
	drv, err := dialPodStoreWithin(ctx, url, prog, podStoreWindow, stderr)
	if err != nil {
		return nil, err
	}
	announced := false
	for {
		s, err := store.ReadSchema(ctx, drv)
		if err == nil {
			err = s.Err()
		}
		if err == nil {
			return drv, nil
		}
		if !awaitsMigration(err) || !time.Now().Before(deadline) {
			drv.Close()
			return nil, err
		}
		if !announced {
			fmt.Fprintf(stderr, "felis %s: %v; waiting for felis-api to migrate the database\n", prog, err)
			announced = true
		}
		if waitCtx(ctx, migrateRetryDelay) != nil {
			drv.Close()
			return nil, err
		}
	}
}

// awaitsMigration also covers a jobs role that has not been granted its tables yet.
func awaitsMigration(err error) bool {
	var pgErr *pgconn.PgError
	return errors.Is(err, store.ErrSchemaBehind) || errors.As(err, &pgErr) && pgErr.Code == "42501" // insufficient_privilege
}

// checkSchema closes drv when the schema is unreadable or refused.
func checkSchema(ctx context.Context, drv *store.PostgresDriver, refuse func(store.Schema) error) (*store.PostgresDriver, error) {
	s, err := store.ReadSchema(ctx, drv)
	if err == nil {
		err = refuse(s)
	}
	if err != nil {
		drv.Close()
		return nil, err
	}
	return drv, nil
}

func isTransientDBStartupError(err error) bool {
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

const migrateRetryDelay = 2 * time.Second

func openDatabaseWithWait(ctx context.Context, dbURL string, maxWait time.Duration, log io.Writer) (*store.PostgresDriver, error) {
	deadline := time.Now().Add(maxWait)
	announced := false
	for {
		drv, err := store.Open(ctx, dbURL)
		if err == nil {
			return drv, nil
		}
		if maxWait <= 0 || !isTransientDBStartupError(err) || time.Now().After(deadline) {
			return nil, err
		}
		if !announced {
			fmt.Fprintln(log, "felis migrate: waiting for database to become ready...")
			announced = true
		}
		if waitErr := waitCtx(ctx, migrateRetryDelay); waitErr != nil {
			return nil, waitErr
		}
	}
}
