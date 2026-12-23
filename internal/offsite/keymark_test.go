package offsite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// putAt stores data under key as modified at t0 plus min minutes.
func putAt(b *memBucket, key string, data []byte, min int) {
	if b.modified == nil {
		b.modified = map[string]time.Time{}
	}
	b.objs[key] = data
	b.modified[key] = now.Add(time.Duration(min) * time.Minute)
}

func TestSyncRefusesAnotherKeysBucket(t *testing.T) {
	for _, marked := range []bool{true, false} {
		t.Run(fmt.Sprintf("marked=%v", marked), func(t *testing.T) {
			cat := &fakeCatalog{rows: []*row{
				{WorldBackup: WorldBackup{ID: "b1", Server: "alpha", Ref: "/a/alpha-1.tar.gz"}, status: "present"},
			}}
			s, b := newSyncer(t, cat)
			other := testKey(t)
			delete(b.objs, keyMark)
			if marked {
				b.objs[keyMark] = []byte(KeyID(other) + "\n")
			}
			writeFile(t, s.ArchiveDir, "alpha-1.tar.gz", 100)
			writeFile(t, s.DBDir, "felis-db-20260924T030000Z-daily.tar", 50)
			for i, name := range []string{"felis-db-20260901T030000Z-daily.tar", "felis-db-20260902T030000Z-daily.tar", "felis-db-20260903T030000Z-daily.tar"} {
				putAt(b, DBKey(name), seal(t, []byte(name), other, DBKey(name)), i)
			}
			// A new host: the wrong key must not record it as the writer either.
			l := testLease(t, "")
			s.Lease = &l
			before := len(b.objs)

			_, err := s.Run(context.Background())
			if !errors.Is(err, ErrKeyMismatch) {
				t.Fatalf("Run error = %v, want ErrKeyMismatch", err)
			}
			if len(b.started) != 0 || len(b.removed) != 0 || len(b.objs) != before {
				t.Errorf("the refused run began puts %v and removed %v", b.started, b.removed)
			}
			if !cat.rows[0].offsite.IsZero() {
				t.Error("the refused run recorded alpha as copied")
			}
			if _, err := os.Stat(l.IDFile); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the refused run made this host an id: %v", err)
			}
		})
	}
}
