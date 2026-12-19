package main

import (
	"os"
	"path/filepath"
	"testing"

	"felis.lolicon.best/internal/software"
)

func TestHibernationGivesBackTheOwnersMaxTickTime(t *testing.T) {
	for _, tc := range []struct {
		name, owner string
		starts      []bool
		want        string
	}{
		{"a custom limit returns once the server stops hibernating", "180000", []bool{true, true, false}, "180000"},
		{"an owner's -1 survives a server that never hibernates", "-1", []bool{false, false}, "-1"},
		{"an owner's -1 survives hibernation being switched off", "-1", []bool{true, false}, "-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, software.ManagedDir), 0o755); err != nil {
				t.Fatal(err)
			}
			props := filepath.Join(dir, "server.properties")
			if err := os.WriteFile(props, []byte("motd=hi\nmax-tick-time="+tc.owner+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, hibernates := range tc.starts {
				if err := writeWatchdog(dir, hibernates); err != nil {
					t.Fatal(err)
				}
			}
			content, err := os.ReadFile(props)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := propertyValue(content, "max-tick-time"); got != tc.want {
				t.Fatalf("max-tick-time = %s, want %s", got, tc.want)
			}
		})
	}
}
