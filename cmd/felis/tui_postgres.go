package main

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"felis.lolicon.best/internal/store"
)

func checkPostgres(dbURL string) error {
	cfg, err := parseDBURL(dbURL)
	if err != nil {
		return fmt.Errorf("invalid database URL: %w", err)
	}
	conn, err := net.DialTimeout("tcp", cfg.addr, 2*time.Second)
	if err != nil {
		return fmt.Errorf("cannot reach PostgreSQL at %s: %w", cfg.addr, err)
	}
	conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	drv, err := store.Open(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	drv.Close()
	return nil
}

type dbCfg struct {
	addr string
	user string
	pass string
	db   string
}

func parseDBURL(rawURL string) (dbCfg, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return dbCfg{}, fmt.Errorf("malformed URL: %w", err)
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return dbCfg{}, fmt.Errorf("malformed URL: unexpected scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return dbCfg{}, fmt.Errorf("malformed URL: no host")
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	dbname := strings.TrimPrefix(u.Path, "/")
	if dbname == "" {
		return dbCfg{}, fmt.Errorf("malformed URL: no database")
	}
	var user, pass string
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	return dbCfg{
		addr: net.JoinHostPort(host, port),
		user: user,
		pass: pass,
		db:   dbname,
	}, nil
}

// readSchema lines the database's recorded migrations up with this build's.
func readSchema(dbURL string) (store.Schema, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	drv, err := store.Open(ctx, dbURL)
	if err != nil {
		return store.Schema{}, err
	}
	defer drv.Close()
	return store.ReadSchema(ctx, drv)
}
