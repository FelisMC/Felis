package main

import "testing"

func TestParseDBURL(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want dbCfg
	}{
		{
			raw: "postgres://felis:p%40ss%3A1@[::1]:5433/felisdb?sslmode=disable",
			want: dbCfg{
				addr: "[::1]:5433",
				user: "felis",
				pass: "p@ss:1",
				db:   "felisdb",
			},
		},
		{
			raw: "postgresql://felis@[2001:db8::1]/game",
			want: dbCfg{
				addr: "[2001:db8::1]:5432",
				user: "felis",
				pass: "",
				db:   "game",
			},
		},
		{
			raw: "postgres://user:pw@db.internal/app",
			want: dbCfg{
				addr: "db.internal:5432",
				user: "user",
				pass: "pw",
				db:   "app",
			},
		},
	} {
		got, err := parseDBURL(tc.raw)
		if err != nil {
			t.Fatalf("parseDBURL(%q): %v", tc.raw, err)
		}
		if got != tc.want {
			t.Errorf("parseDBURL(%q) = %+v, want %+v", tc.raw, got, tc.want)
		}
	}

	for _, bad := range []string{
		"http://user:pw@localhost/db",
		"postgres:///db",
		"postgres://localhost/",
		"not-a-url",
	} {
		if got, err := parseDBURL(bad); err == nil {
			t.Errorf("parseDBURL(%q) = %+v, nil; want error", bad, got)
		}
	}
}
