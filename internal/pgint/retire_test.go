//go:build pgint

package pgint

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/reaper"
)

func retireColumns(t *testing.T, name string) (sql.NullTime, bool) {
	t.Helper()
	var at sql.NullTime
	var del bool
	if err := db.QueryRow(`SELECT retire_requested_at, retire_delete FROM servers WHERE name = $1`, name).Scan(&at, &del); err != nil {
		t.Fatalf("retirement of %s: %v", name, err)
	}
	return at, del
}

func TestRetiringServerIsNotClaimable(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "rtclaim")
	other := newUser(t, "user", "rtclaim-other")
	sfx := suffix(t)
	free, freeRetiring, mine, mineRetiring, theirs := "rcf-"+sfx, "rcr-"+sfx, "rco-"+sfx, "rcm-"+sfx, "rct-"+sfx
	for _, n := range []string{free, freeRetiring} {
		mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 100, 128, 1)`, n)
	}
	seedOwnedServer(t, mine, u.ID, false)
	seedOwnedServer(t, mineRetiring, u.ID, false)
	seedOwnedServer(t, theirs, other.ID, false)
	released, err := repo.RequestRetire(ctx, freeRetiring, "", false, false)
	if err != nil {
		t.Fatalf("RequestRetire(%s): %v", freeRetiring, err)
	}
	deleting, err := repo.RequestRetire(ctx, mineRetiring, u.ID, true, false)
	if err != nil {
		t.Fatalf("RequestRetire(%s): %v", mineRetiring, err)
	}
	if _, err := repo.RequestRetire(ctx, theirs, other.ID, false, false); err != nil {
		t.Fatalf("RequestRetire(%s): %v", theirs, err)
	}

	if ok, err := repo.ClaimServer(ctx, freeRetiring, u.ID); err == nil || ok || !strings.Contains(err.Error(), "given up") {
		t.Fatalf("claiming a server being released = (%v, %v), want a refusal that names the release", ok, err)
	}
	if o := serverOwner(t, freeRetiring); o != "" {
		t.Fatalf("the refused claim left owner %q", o)
	}

	views, err := repo.MyServers(ctx, u.ID)
	if err != nil {
		t.Fatalf("MyServers: %v", err)
	}
	got := map[string]string{}
	for _, v := range views {
		if strings.HasSuffix(v.Name, sfx) {
			retiring := "none"
			if v.Retiring != nil {
				retiring = fmt.Sprintf("delete=%v", v.Retiring.Delete)
				if !v.Retiring.RequestedAt.Equal(deleting.RequestedAt) {
					retiring += " at another time"
				}
			}
			got[v.Name] = fmt.Sprintf("owned=%v claimable=%v retiring=%s", v.Owned, v.Claimable, retiring)
		}
	}
	want := map[string]string{
		free:         "owned=false claimable=true retiring=none",
		freeRetiring: "owned=false claimable=false retiring=none",
		mine:         "owned=true claimable=false retiring=none",
		mineRetiring: "owned=true claimable=false retiring=delete=true",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("MyServers = %v\nwant       %v", got, want)
	}

	owners, err := repo.ServerOwners(ctx)
	if err != nil {
		t.Fatalf("ServerOwners: %v", err)
	}
	for n, w := range map[string]*api.RetireState{free: nil, mine: nil, freeRetiring: &released, mineRetiring: &deleting} {
		r := owners[n].Retire
		if (r == nil) != (w == nil) || (r != nil && (r.Delete != w.Delete || !r.RequestedAt.Equal(w.RequestedAt))) {
			t.Errorf("ServerOwners[%s].Retire = %+v, want %+v", n, r, w)
		}
	}
	if r := owners[theirs].Retire; r == nil || r.Delete {
		t.Errorf("ServerOwners[%s].Retire = %+v, want another owner's give-up", theirs, r)
	}

	// Taken back, the server may be claimed again.
	if err := repo.CancelRetire(ctx, freeRetiring, true); err != nil {
		t.Fatalf("CancelRetire: %v", err)
	}
	if ok, err := repo.ClaimServer(ctx, freeRetiring, u.ID); err != nil || !ok {
		t.Fatalf("claim after the cancel = (%v, %v)", ok, err)
	}
	for _, n := range []string{mineRetiring, theirs} {
		if err := repo.CancelRetire(ctx, n, true); err != nil {
			t.Fatalf("CancelRetire(%s): %v", n, err)
		}
	}
}

func TestTheFormerOwnerCannotGiveUpAnAssignedServer(t *testing.T) {
	ctx := context.Background()
	former, next := newUser(t, "user", "rtformer"), newUser(t, "user", "rtnext")
	name := "rrh-" + suffix(t)
	seedOwnedServer(t, name, former.ID, false)
	size := api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}
	if _, _, err := repo.AssignServer(ctx, name, next.ID, nil, size, true); err != nil {
		t.Fatalf("AssignServer: %v", err)
	}
	if _, err := repo.RequestRetire(ctx, name, former.ID, false, false); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("RequestRetire for the former owner = %v, want ErrConflict", err)
	}
	if at, _ := retireColumns(t, name); at.Valid || serverOwner(t, name) != next.ID {
		t.Fatalf("the refused request is recorded = %v, owner %q; want no request and %s", at.Valid, serverOwner(t, name), next.ID)
	}
}

func TestDeletionOfAnEntryTargetIsRefusedAndKeepsAnEarlierRelease(t *testing.T) {
	ctx := context.Background()
	owner := newUser(t, "user", "rtentry")
	name := "rte-" + suffix(t)
	seedOwnedServer(t, name, owner.ID, false)
	if _, err := repo.RequestRetire(ctx, name, owner.ID, false, false); err != nil {
		t.Fatalf("release: %v", err)
	}
	const policy = "player_entry_policy"
	defer db.ExecContext(ctx, `DELETE FROM platform_settings WHERE key = $1`, policy)
	for _, field := range []string{"defaultServer", "fallbackServer"} {
		if err := repo.SetSetting(ctx, policy, []byte(fmt.Sprintf(`{%q: %q}`, field, name))); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.RequestRetire(ctx, name, owner.ID, true, false); err == nil || errors.Is(err, api.ErrConflict) {
			t.Fatalf("a server named as %s was marked for deletion", field)
		}
		if at, deleting := retireColumns(t, name); !at.Valid || deleting {
			t.Fatalf("after the refusal released=%v deleting=%v, want the earlier release alone", at.Valid, deleting)
		}
	}
}

func TestCancellingForADeletedOwnerLeavesTheServerClaimable(t *testing.T) {
	ctx := context.Background()
	gone := newUser(t, "user", "rtgone")
	name := "rrg-" + suffix(t)
	seedOwnedServer(t, name, gone.ID, false)
	if err := repo.DeleteUser(ctx, gone.ID, "pgint", func(context.Context, string) error { return nil }); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if err := repo.CancelRetire(ctx, name, true); err != nil {
		t.Fatalf("CancelRetire: %v", err)
	}
	if owner := serverOwner(t, name); owner != "" {
		t.Fatalf("the kept server still belongs to the deleted account %s", owner)
	}
}

func TestAccountWithProtectedServersCannotBeDeleted(t *testing.T) {
	ctx := context.Background()
	u := newUser(t, "user", "rtprot")
	name := "rrp-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	mustExec(t, `UPDATE servers SET protected = true WHERE name = $1`, name)
	deleteUser := func() error {
		return repo.DeleteUser(ctx, u.ID, "pgint", func(context.Context, string) error { return nil })
	}
	if err := deleteUser(); err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("DeleteUser = %v, want a refusal that names %s", err, name)
	}
	if at, _ := retireColumns(t, name); at.Valid || serverOwner(t, name) != u.ID {
		t.Fatalf("the refused deletion queued the protected server for removal")
	}
	mustExec(t, `UPDATE servers SET protected = false WHERE name = $1`, name)
	if err := deleteUser(); err != nil {
		t.Fatalf("DeleteUser without protection: %v", err)
	}
}

func TestEndedAccountsReceiveNoServers(t *testing.T) {
	ctx := context.Background()
	disabled, deleted := newUser(t, "user", "rtoff"), newUser(t, "user", "rtdel")
	mustExec(t, `UPDATE users SET disabled = true WHERE id = $1`, disabled.ID)
	mustExec(t, `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted.ID)
	free := "rrn-" + suffix(t)
	mustExec(t, `INSERT INTO servers (name, cached_cpu_milli, cached_memory_mb, cached_storage_mb) VALUES ($1, 100, 128, 1)`, free)
	size := api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}
	for _, u := range []*api.UserView{disabled, deleted} {
		if ok, err := repo.ClaimServer(ctx, free, u.ID); err == nil || ok {
			t.Errorf("claim by %s = (%v, %v), want a refusal", u.Username, ok, err)
		}
		if _, _, err := repo.AssignServer(ctx, free, u.ID, nil, size, true); !errors.Is(err, api.ErrUnknownAssignee) {
			t.Errorf("assignment to %s = %v, want %v", u.Username, err, api.ErrUnknownAssignee)
		}
	}
	if owner := serverOwner(t, free); owner != "" {
		t.Fatalf("the server went to the ended account %s", owner)
	}
}

func TestEitherTheCancelOrTheRemovalWins(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	u := newUser(t, "user", "rtrace")
	name := "rrc-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	request := func() reaper.Candidate {
		t.Helper()
		if _, err := repo.RequestRetire(ctx, name, u.ID, true, false); err != nil {
			t.Fatalf("RequestRetire: %v", err)
		}
		c, ok, err := st.ActiveServer(ctx, name)
		if err != nil || !ok {
			t.Fatalf("ActiveServer = (%+v, %v, %v)", c, ok, err)
		}
		return c
	}

	seen := request()
	if err := repo.CancelRetire(ctx, name, true); err != nil {
		t.Fatalf("CancelRetire: %v", err)
	}
	if err := st.StartRemoval(ctx, seen); !errors.Is(err, reaper.ErrNotQuiet) {
		t.Fatalf("StartRemoval after the cancel = %v, want ErrNotQuiet", err)
	}
	if err := st.DeleteServerRow(ctx, name, mustNow()); !errors.Is(err, reaper.ErrNotQuiet) {
		t.Fatalf("DeleteServerRow after the cancel = %v, want ErrNotQuiet", err)
	}

	seen = request()
	if err := st.StartRemoval(ctx, seen); err != nil {
		t.Fatalf("StartRemoval: %v", err)
	}
	if err := repo.CancelRetire(ctx, name, true); !errors.Is(err, api.ErrRemovalStarted) {
		t.Fatalf("CancelRetire after the removal started = %v, want ErrRemovalStarted", err)
	}
	if err := st.StartRemoval(ctx, seen); err != nil {
		t.Fatalf("StartRemoval by the next run after an interruption: %v", err)
	}
	if err := st.DeleteServerRow(ctx, name, mustNow()); err != nil {
		t.Fatalf("DeleteServerRow: %v", err)
	}
}

func TestServerRecordTellsAnAnnouncedIdleRemovalFromAStartedOne(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	u := newUser(t, "user", "rtidle")
	name := "rri-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	mustExec(t, `UPDATE servers SET idle_notice_at = now() WHERE name = $1`, name)
	check := func(when string, announced, started bool) {
		t.Helper()
		rec, err := repo.ServerByName(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if (rec.Idle != nil) != announced || rec.RemovalStarted != started {
			t.Fatalf("%s: idle = %+v, started %v; want announced %v and started %v", when, rec.Idle, rec.RemovalStarted, announced, started)
		}
		owners, err := repo.ServerOwners(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if owners[name].RemovalStarted != started {
			t.Fatalf("%s: the list of owners says started %v, want %v", when, owners[name].RemovalStarted, started)
		}
	}
	check("after the notice", true, false)
	seen, ok, err := st.ActiveServer(ctx, name)
	if err != nil || !ok {
		t.Fatalf("ActiveServer = (%+v, %v, %v)", seen, ok, err)
	}
	if err := st.StartRemoval(ctx, seen); err != nil {
		t.Fatalf("StartRemoval: %v", err)
	}
	check("after the removal began", true, true)
	mustExec(t, `UPDATE servers SET idle_notice_at = NULL WHERE name = $1`, name)
	check("without its notice", false, true)
	if err := repo.RecordActivity(ctx, []string{name}); err != nil {
		t.Fatal(err)
	}
	check("after the server was used again", false, false)
}

func TestInterruptedRemovalHoldsOnlyUntilTheServerIsUsedAgain(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	admin := newUser(t, "owner", "rtmark-admin")
	u, next := newUser(t, "user", "rtmark"), newUser(t, "user", "rtmark-next")
	name := "rrm-" + suffix(t)
	seedOwnedServer(t, name, u.ID, false)
	idle, ok, err := st.ActiveServer(ctx, name)
	if err != nil || !ok {
		t.Fatalf("ActiveServer = (%+v, %v, %v)", idle, ok, err)
	}
	if err := st.StartRemoval(ctx, idle); err != nil {
		t.Fatalf("StartRemoval: %v", err)
	}

	size := api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}
	if _, _, err := repo.AssignServer(ctx, name, next.ID, nil, size, true); !errors.Is(err, api.ErrAssignRetiring) {
		t.Fatalf("assignment while the world is being removed = %v, want ErrAssignRetiring", err)
	}
	if _, err := repo.SetServerProtected(ctx, name, true, admin.ID); !errors.Is(err, api.ErrRemovalStarted) {
		t.Fatalf("protection while the world is being removed = %v, want ErrRemovalStarted", err)
	}
	free := "rrf-" + suffix(t)
	seedOwnerless(t, free, 128)
	idle, ok, err = st.ActiveServer(ctx, free)
	if err != nil || !ok {
		t.Fatalf("ActiveServer = (%+v, %v, %v)", idle, ok, err)
	}
	if err := st.StartRemoval(ctx, idle); err != nil {
		t.Fatalf("StartRemoval of a server without an owner: %v", err)
	}
	if ok, err := repo.ClaimServer(ctx, free, next.ID); err == nil || ok || !strings.Contains(err.Error(), "given up") {
		t.Fatalf("claim while the world is being removed = (%v, %v), want a refusal that names the removal", ok, err)
	}

	if err := repo.RecordActivity(ctx, []string{name}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RequestRetire(ctx, name, u.ID, true, false); err != nil {
		t.Fatalf("RequestRetire: %v", err)
	}
	if err := repo.CancelRetire(ctx, name, true); err != nil {
		t.Fatalf("CancelRetire of a new request after an older interrupted removal: %v", err)
	}
	if _, err := repo.SetServerProtected(ctx, name, true, admin.ID); err != nil {
		t.Fatalf("protection after the server was used again: %v", err)
	}
	if _, _, err := repo.AssignServer(ctx, name, next.ID, nil, size, true); err != nil {
		t.Fatalf("assignment after the server was used again: %v", err)
	}
}

// fleetCluster lists servers by uid; any other row reads as a server whose CRD is gone, which the reaper never touches.
type fleetCluster struct {
	uids          map[string]string
	deletedPVC    []string
	deletedServer []string
}

func (c *fleetCluster) Inspect(_ context.Context, name string) (reaper.ServerCRD, error) {
	uid, ok := c.uids[name]
	if !ok {
		return reaper.ServerCRD{}, reaper.ErrNotFound
	}
	return reaper.ServerCRD{PVC: reaper.WorldPVCName(name), UID: uid}, nil
}

func (c *fleetCluster) HoldWorld(ctx context.Context, _ string) (context.Context, func(), error) {
	return ctx, func() {}, nil
}

func (c *fleetCluster) WorldExists(_ context.Context, pvc string) (bool, error) {
	for _, gone := range c.deletedPVC {
		if gone == pvc {
			return false, nil
		}
	}
	return true, nil
}

func (c *fleetCluster) WorldVolumes(ctx context.Context, server string) ([]string, error) {
	if _, ok := c.uids[server]; !ok {
		return nil, fmt.Errorf("unexpected look at the volumes of %s", server)
	}
	pvc := reaper.WorldPVCName(server)
	if exists, err := c.WorldExists(ctx, pvc); err != nil || !exists {
		return nil, err
	}
	return []string{pvc}, nil
}

func (c *fleetCluster) OldCopies(context.Context, string, time.Duration) ([]string, time.Time, error) {
	return nil, time.Time{}, nil
}

func (c *fleetCluster) DeletePVC(_ context.Context, pvc string) error {
	c.deletedPVC = append(c.deletedPVC, pvc)
	return nil
}

func (c *fleetCluster) ClearOwnerSettings(context.Context, string, string) error { return nil }

func (c *fleetCluster) DeleteServer(_ context.Context, name, uid string) error {
	if c.uids[name] != uid {
		return fmt.Errorf("DeleteServer(%s, %s): the server has uid %s", name, uid, c.uids[name])
	}
	c.deletedServer = append(c.deletedServer, name)
	delete(c.uids, name)
	return nil
}

func TestRetirementThroughTheReaper(t *testing.T) {
	ctx := context.Background()
	st := reaper.NewPGStore(db)
	u := newUser(t, "user", "rtreap")
	sfx := suffix(t)
	given, doomed, bystander := "rrg-"+sfx, "rrd-"+sfx, "rrb-"+sfx
	cl := &fleetCluster{uids: map[string]string{}}
	for _, n := range []string{given, doomed, bystander} {
		if err := repo.SeedServer(ctx, n, n+"-s", 100, 128, 1); err != nil {
			t.Fatalf("SeedServer(%s): %v", n, err)
		}
		mustExec(t, `UPDATE servers SET owner_id = $2, claimed_at = now() - interval '30 days', last_active_at = now() - interval '5 minutes'
			WHERE name = $1`, n, u.ID)
		mustExec(t, `INSERT INTO server_allowlist (server_name, mc_uuid) VALUES ($1, $2)`, n, testUUID(t))
		cl.uids[n] = "uid-" + n
	}
	if _, err := repo.RequestRetire(ctx, given, u.ID, false, false); err != nil {
		t.Fatalf("RequestRetire(%s): %v", given, err)
	}
	if _, err := repo.RequestRetire(ctx, doomed, u.ID, true, false); err != nil {
		t.Fatalf("RequestRetire(%s): %v", doomed, err)
	}

	ar := &reclaimArchiver{}
	r := &reaper.Reaper{Cfg: reaper.DefaultConfig(), Store: st, Cluster: cl, Archiver: ar}
	if _, err := r.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	mineOnly := func(refs []string) string {
		var out []string
		for _, ref := range refs {
			for _, n := range []string{given, doomed, bystander} {
				if strings.Contains(ref, n) {
					out = append(out, strings.Replace(ref, n, map[string]string{given: "given", doomed: "doomed", bystander: "bystander"}[n], 1))
				}
			}
		}
		return strings.Join(out, " ")
	}
	if got, want := mineOnly(cl.deletedPVC), "world-doomed-0 world-given-0"; got != want {
		t.Fatalf("volumes deleted: %q, want %q", got, want)
	}
	if got, want := mineOnly(cl.deletedServer), "doomed"; got != want {
		t.Fatalf("servers deleted: %q, want %q", got, want)
	}
	if got, want := mineOnly(ar.archived), "/archives/doomed-new.tar.gz /archives/given-new.tar.gz"; got != want {
		t.Fatalf("archived: %q, want %q", got, want)
	}

	type row struct {
		owner          sql.NullString
		deleted, retir sql.NullTime
		aliases, allow int
		archives       string
		audit          string
	}
	read := func(n string) row {
		t.Helper()
		var r row
		if err := db.QueryRowContext(ctx,
			`SELECT owner_id, deleted_at, retire_requested_at,
			        (SELECT count(*) FROM server_aliases WHERE server_name = s.name),
			        (SELECT count(*) FROM server_allowlist WHERE server_name = s.name),
			        (SELECT COALESCE(string_agg(reason || ':' || status || ':' || COALESCE(former_owner, ''), ','), '') FROM world_backups WHERE server_name = s.name),
			        (SELECT COALESCE(string_agg(action, ',' ORDER BY id), '') FROM audit_logs WHERE server_name = s.name AND source = 'reaper')
			 FROM servers s WHERE name = $1`, n).Scan(&r.owner, &r.deleted, &r.retir, &r.aliases, &r.allow, &r.archives, &r.audit); err != nil {
			t.Fatalf("read %s: %v", n, err)
		}
		return r
	}
	g := read(given)
	if g.owner.Valid || g.deleted.Valid || g.retir.Valid || g.aliases != 1 || g.allow != 0 ||
		g.archives != "released:present:"+u.ID || g.audit != reaper.ActionReleaseWorld {
		t.Fatalf("given up: %+v; want released, still listed at its subdomain, its archive kept as the owner's", g)
	}
	d := read(doomed)
	if d.owner.Valid || !d.deleted.Valid || d.retir.Valid || d.aliases != 0 || d.allow != 0 ||
		d.archives != "released:present:"+u.ID || d.audit != reaper.ActionDeleteServer {
		t.Fatalf("deleted: %+v; want the row marked deleted, its subdomain freed, its archive kept", d)
	}
	b := read(bystander)
	if b.owner.String != u.ID || b.deleted.Valid || b.aliases != 1 || b.allow != 1 || b.archives != "" || b.audit != "" {
		t.Fatalf("the bystander changed: %+v", b)
	}

	// Nothing is left for the next run.
	if _, err := r.RunOnce(ctx); err != nil {
		t.Fatalf("second RunOnce: %v", err)
	}
	if got := mineOnly(ar.archived) + " | " + mineOnly(cl.deletedServer); got != "/archives/doomed-new.tar.gz /archives/given-new.tar.gz | doomed" {
		t.Fatalf("the second run did more: %s", got)
	}

	if err := repo.SeedServer(ctx, doomed, doomed+"-s", 200, 256, 2); err != nil {
		t.Fatalf("a new server under the deleted one's name: %v", err)
	}
	if at, del := retireColumns(t, doomed); at.Valid || del {
		t.Fatalf("the new server inherited a retirement: at=%v delete=%v", at, del)
	}
	if rec, err := repo.ServerBySubdomain(ctx, doomed+"-s"); err != nil || rec.Name != doomed || rec.OwnerID != "" || rec.Retire != nil {
		t.Fatalf("the new server = %+v, %v; want it unowned at the freed subdomain", rec, err)
	}
}
