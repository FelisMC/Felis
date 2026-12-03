package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"felis.lolicon.best/internal/store"
)

func TestOpenPodStoreRetriesARefusedDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	window, interval := podDBWindow, podDBInterval
	podDBWindow, podDBInterval = 200*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { podDBWindow, podDBInterval = window, interval })

	var stderr bytes.Buffer
	start := time.Now()
	_, err = openPodStore(context.Background(), fmt.Sprintf("postgres://felis@%s/felis?sslmode=disable", addr), "reaper", &stderr)
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("err = %v, want a refused dial", err)
	}
	if elapsed := time.Since(start); elapsed < podDBWindow {
		t.Fatalf("gave up after %s, inside the %s window", elapsed, podDBWindow)
	}
	lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
	if len(lines) < 2 || len(lines) > 11 {
		t.Fatalf("%d retry lines in a 200ms window at 20ms:\n%s", len(lines), stderr.String())
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "felis reaper: failed to connect to `user=felis database=felis`: ") ||
			!strings.HasSuffix(l, "; retrying (a pod that has just started waits for the network policy to admit it)") {
			t.Fatalf("retry line %q", l)
		}
	}
}

func TestOpenDatabaseWithWaitRetriesTransientStartupErrors(t *testing.T) {
	origOpen, origDelay := migrateOpenStore, migrateRetryDelay
	t.Cleanup(func() {
		migrateOpenStore, migrateRetryDelay = origOpen, origDelay
	})
	migrateRetryDelay = 5 * time.Millisecond

	var attempts int
	var logBuf strings.Builder
	migrateOpenStore = func(context.Context, string) (*store.PostgresDriver, error) {
		attempts++
		if attempts < 3 {
			return nil, errors.New("dial tcp 10.43.0.10:5432: connect: connection refused")
		}
		return nil, nil
	}
	if _, err := openDatabaseWithWait(context.Background(), "postgres://unused", time.Second, &logBuf); err != nil {
		t.Fatalf("unexpected error after retries: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if !strings.Contains(logBuf.String(), "waiting for database") {
		t.Fatalf("expected waiting notice in log, got %q", logBuf.String())
	}

	// Auth errors must fail immediately without waiting.
	attempts = 0
	migrateOpenStore = func(context.Context, string) (*store.PostgresDriver, error) {
		attempts++
		return nil, errors.New("FATAL: password authentication failed for user felis")
	}
	if _, err := openDatabaseWithWait(context.Background(), "postgres://unused", time.Second, &logBuf); err == nil || attempts != 1 {
		t.Fatalf("permanent error should fail on attempt 1, got attempts=%d err=%v", attempts, err)
	}
}
