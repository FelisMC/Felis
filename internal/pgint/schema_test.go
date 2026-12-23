//go:build pgint

package pgint

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"felis.lolicon.best/internal/store"
)

func TestSchemaGuard(t *testing.T) {
	ctx := context.Background()
	main, err := store.Open(ctx, os.Getenv("FELIS_TEST_PG_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	schemaErr := func(d store.Driver) error {
		s, err := store.ReadSchema(ctx, d)
		if err != nil {
			return err
		}
		return s.Err()
	}
	if err := schemaErr(main); err != nil {
		t.Fatalf("the migrated database is refused: %v", err)
	}

	const schema = "pgint_schema_guard"
	if _, err := db.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE") })
	dsn := os.Getenv("FELIS_TEST_PG_URL")
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	other, err := store.Open(ctx, dsn+sep+"search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	if err := schemaErr(other); !errors.Is(err, store.ErrSchemaBehind) {
		t.Fatalf("an unmigrated schema gives %v, want ErrSchemaBehind", err)
	}

	ms, err := store.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.EnsureVersionTable(ctx); err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if _, err := other.DB().ExecContext(ctx, "INSERT INTO schema_migrations (version, name) VALUES ($1, $2)", m.Version, m.Name); err != nil {
			t.Fatal(err)
		}
	}
	if err := schemaErr(other); err != nil {
		t.Fatalf("a schema with every version recorded is refused: %v", err)
	}
	if _, err := other.DB().ExecContext(ctx, "INSERT INTO schema_migrations (version, name) VALUES (9999, 'from_a_newer_release')"); err != nil {
		t.Fatal(err)
	}
	err = schemaErr(other)
	if !errors.Is(err, store.ErrSchemaNewer) || !strings.Contains(err.Error(), "9999") {
		t.Fatalf("a schema with a newer version recorded gives %v, want ErrSchemaNewer naming 9999", err)
	}
	if _, err := store.Up(ctx, other, ms); !errors.Is(err, store.ErrSchemaNewer) {
		t.Fatalf("Up on a newer schema = %v, want ErrSchemaNewer", err)
	}
}
