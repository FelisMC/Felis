package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felis.lolicon.best/internal/hibernate"
)

func TestHibernateTakesTheActionBeforeItsFlags(t *testing.T) {
	a, ok := parseHibernate([]string{"thaw", "--container", "c0ffee", "--expect", "966367641"}, io.Discard)
	if !ok || a.action != "thaw" || a.container != "c0ffee" || a.expect != 966367641 || a.root != "/host/cgroup" {
		t.Fatalf("parse = %+v, %v", a, ok)
	}
	for _, args := range [][]string{{"--container", "c0ffee", "freeze"}, {"freeze"}, {"pause", "--container", "c0ffee"}} {
		if _, ok := parseHibernate(args, io.Discard); ok {
			t.Fatalf("%q parsed", args)
		}
	}
}

func TestRunHibernateRejectsUnknownAction(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "c0ffee"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := runHibernate(hibernate.Host{CgroupRoot: root}, hibernateAction("bogus"), "c0ffee", 0)
	if err == nil || !strings.Contains(err.Error(), "unknown hibernate action") {
		t.Fatalf("runHibernate bogus = %v, want unknown hibernate action error", err)
	}
}
