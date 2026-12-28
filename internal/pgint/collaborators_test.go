//go:build pgint

package pgint

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/api"
)

func TestProtectedServersAndCollaboratorsPGContract(t *testing.T) {
	ctx := context.Background()
	sfx := suffix(t)
	owner := newUser(t, "owner", "po-"+sfx)
	admin := newUser(t, "admin", "pa-"+sfx)
	opUser := newUser(t, "user", "op-"+sfx)
	mgrUser := newUser(t, "user", "mg-"+sfx)
	srvOwner := newUser(t, "user", "so-"+sfx)
	prevOwner := newUser(t, "user", "previous")

	protSrv := "pg-prot-" + sfx
	openSrv := "pg-open-" + sfx
	freeProt := "pg-free-" + sfx
	for _, n := range []string{protSrv, openSrv, freeProt} {
		if err := repo.SeedServer(ctx, n, n+"-sub", 1000, 2048, 10240); err != nil {
			t.Fatalf("SeedServer(%s): %v", n, err)
		}
	}
	if _, _, err := repo.AssignServer(ctx, protSrv, srvOwner.ID, nil, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true); err != nil {
		t.Fatalf("AssignServer(prot): %v", err)
	}
	if _, _, err := repo.AssignServer(ctx, openSrv, opUser.ID, nil, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true); err != nil {
		t.Fatalf("AssignServer(open): %v", err)
	}

	if _, err := repo.RequestRetire(ctx, protSrv, srvOwner.ID, false, false); err != nil {
		t.Fatalf("RequestRetire: %v", err)
	}
	next := time.Now().Add(time.Hour)
	nightly := newSchedule(protSrv, srvOwner.ID, api.StepBackup, &next)
	nightly.AuthorID = admin.ID
	mustCreateSchedule(t, nightly)

	if withdrawn, err := repo.SetServerProtected(ctx, protSrv, true, owner.ID); err != nil || !withdrawn {
		t.Fatalf("SetServerProtected(true) = (%v, %v), want the pending release withdrawn", withdrawn, err)
	}
	if rec, err := repo.ServerByName(ctx, protSrv); err != nil || rec.Retire != nil || !rec.Protected || rec.OwnerID != srvOwner.ID {
		t.Fatalf("server after protecting it = (%+v, %v), want it kept by its owner", rec, err)
	}
	due, err := repo.DueSchedules(ctx, next.Add(time.Minute))
	if err != nil {
		t.Fatalf("DueSchedules: %v", err)
	}
	for _, d := range due {
		if d.Server == protSrv && d.AuthorLostAccess {
			t.Fatal("protecting the server left its nightly backup with an author who may no longer manage it")
		}
	}
	if withdrawn, err := repo.SetServerProtected(ctx, freeProt, true, owner.ID); err != nil || withdrawn {
		t.Fatalf("SetServerProtected(freeProt) = (%v, %v)", withdrawn, err)
	}
	if _, err := repo.SetServerProtected(ctx, "pg-missing-"+sfx, true, owner.ID); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("SetServerProtected(missing) = %v, want ErrNotFound", err)
	}

	if _, err := repo.UpsertServerCollaborator(ctx, protSrv, srvOwner.ID, opUser.ID, api.CollabRoleOperator, owner.ID); err != nil {
		t.Fatalf("UpsertServerCollaborator(opUser): %v", err)
	}
	if _, err := repo.UpsertServerCollaborator(ctx, protSrv, srvOwner.ID, mgrUser.ID, api.CollabRoleManager, owner.ID); err != nil {
		t.Fatalf("UpsertServerCollaborator(mgrUser): %v", err)
	}
	if _, err := repo.UpsertServerCollaborator(ctx, protSrv, srvOwner.ID, opUser.ID, api.CollabRoleManager, owner.ID); err != nil {
		t.Fatalf("UpsertServerCollaborator(upgrade): %v", err)
	}
	if role, err := repo.UserCollaboratorRole(ctx, protSrv, opUser.ID); err != nil || role != api.CollabRoleManager {
		t.Fatalf("UserCollaboratorRole = %q, %v; want manager", role, err)
	}
	if _, err := repo.UpsertServerCollaborator(ctx, protSrv, srvOwner.ID, opUser.ID, api.CollabRoleOperator, owner.ID); err != nil {
		t.Fatalf("UpsertServerCollaborator(downgrade): %v", err)
	}

	list, err := repo.ServerCollaborators(ctx, protSrv)
	if err != nil || len(list) != 2 {
		t.Fatalf("ServerCollaborators = %+v, %v; want 2", list, err)
	}
	cands, err := repo.CollaboratorCandidates(ctx, protSrv, "", 200)
	if err != nil {
		t.Fatalf("CollaboratorCandidates: %v", err)
	}
	for _, c := range cands {
		if c.ID == owner.ID || c.Role == "owner" {
			t.Fatalf("CollaboratorCandidates leaked owner account: %+v", c)
		}
	}
	matched, err := repo.CollaboratorCandidates(ctx, protSrv, sfx, 200)
	if err != nil {
		t.Fatalf("CollaboratorCandidates(query): %v", err)
	}
	got := map[string]bool{}
	for _, c := range matched {
		got[c.ID] = true
	}
	if !got[admin.ID] || len(got) != 1 {
		t.Fatalf("CollaboratorCandidates(%q) = %+v; want only the unassigned admin", sfx, matched)
	}
	if literal, err := repo.CollaboratorCandidates(ctx, protSrv, "pa_"+sfx, 200); err != nil || len(literal) != 0 {
		t.Fatalf("CollaboratorCandidates(pa_) = %+v, %v; an underscore must match only itself", literal, err)
	}
	addr := "hidden-" + sfx + "@candidate.test"
	if _, err := repo.ChangeOwnEmail(ctx, srvOwner.ID, addr, api.SignInSupport{}, api.KeptAccess{}); err != nil {
		t.Fatalf("ChangeOwnEmail: %v", err)
	}
	if part, err := repo.CollaboratorCandidates(ctx, openSrv, "@candidate.test", 200); err != nil || len(part) != 0 {
		t.Fatalf("CollaboratorCandidates(part of an email) = %+v, %v; want none", part, err)
	}
	if whole, err := repo.CollaboratorCandidates(ctx, openSrv, strings.ToUpper(addr), 200); err != nil || len(whole) != 1 || whole[0].ID != srvOwner.ID {
		t.Fatalf("CollaboratorCandidates(complete email) = %+v, %v; want its account", whole, err)
	}

	if ok, err := repo.HasAnyCollaboratorAccess(ctx, admin.ID); err != nil || ok {
		t.Fatalf("HasAnyCollaboratorAccess(admin) = %v, %v; want false", ok, err)
	}
	if ok, err := repo.HasAnyCollaboratorAccess(ctx, mgrUser.ID); err != nil || !ok {
		t.Fatalf("HasAnyCollaboratorAccess(mgr) = %v, %v; want true", ok, err)
	}

	// MyServers exposes collaborator servers and excludes protected unclaimed ones.
	mineMgr, err := repo.MyServers(ctx, mgrUser.ID)
	if err != nil {
		t.Fatalf("MyServers(mgr): %v", err)
	}
	foundProt := false
	for _, v := range mineMgr {
		if v.Name == freeProt {
			t.Fatalf("MyServers exposed protected unclaimed server %s", freeProt)
		}
		if v.Name == protSrv {
			foundProt = true
			if v.AccessRole != api.AccessRoleManager || !v.Protected || v.Claimable || v.Owned {
				t.Fatalf("protSrv view = %+v", v)
			}
		}
	}
	if !foundProt {
		t.Fatal("MyServers omitted collaborated protected server")
	}

	// Unclaimed protected server cannot be claimed even with quota.
	if ok, err := repo.ClaimServer(ctx, freeProt, mgrUser.ID); err == nil || ok || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("ClaimServer(protected) = %v, %v; want a refusal that names the protection", ok, err)
	}
	if _, err := repo.RequestRetire(ctx, protSrv, srvOwner.ID, false, false); !errors.Is(err, api.ErrConflict) {
		t.Fatalf("RequestRetire after the server became protected = %v, want ErrConflict", err)
	}

	// On a protected server, PatchServerPorts admits its owner and managers and refuses operators and unrelated accounts.
	if err := repo.PatchServerPorts(ctx, protSrv, mgrUser.ID, func() error { return nil }); err != nil {
		t.Fatalf("PatchServerPorts(manager): %v", err)
	}
	if err := repo.PatchServerPorts(ctx, protSrv, opUser.ID, func() error { return nil }); err == nil {
		t.Fatal("PatchServerPorts(operator) unexpectedly succeeded")
	}
	if err := repo.PatchServerPorts(ctx, protSrv, srvOwner.ID, func() error { return nil }); err != nil {
		t.Fatalf("PatchServerPorts(owner on protected): %v", err)
	}
	if err := repo.PatchServerPorts(ctx, protSrv, prevOwner.ID, func() error { return nil }); err == nil {
		t.Fatal("PatchServerPorts(previous owner on protected) unexpectedly succeeded")
	}

	// Backups scoping across Admin, owner, previous owner and Collaborator.
	now := time.Now().UTC()
	insBackup := func(id, srv, former string) {
		mustExec(t, `INSERT INTO world_backups (id, server_name, former_owner, backup_ref, size_bytes, reason, status, created_at, expires_at)
			VALUES ($1, $2, NULLIF($3, ''), $4, 100, 'manual', 'present', $5, $6)`,
			id, srv, former, "/arc/"+id+".tar.gz", now, now.Add(24*time.Hour))
	}
	bProtOwned, bProtPrev, bOpen := "bpo-"+sfx, "bpp-"+sfx, "bo-"+sfx
	insBackup(bProtOwned, protSrv, srvOwner.ID)
	insBackup(bProtPrev, protSrv, prevOwner.ID)
	insBackup(bOpen, openSrv, opUser.ID)

	adminBackups, _, err := repo.BackupsForAdmin(ctx, admin.ID, api.BackupListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("BackupsForAdmin: %v", err)
	}
	for _, b := range adminBackups {
		if b.ServerName == protSrv {
			t.Fatalf("BackupsForAdmin leaked protected server backup %+v", b)
		}
	}

	mgrBackups, _, err := repo.BackupsForUser(ctx, mgrUser.ID, api.BackupListOpts{Server: protSrv, Limit: 100})
	if err != nil {
		t.Fatalf("BackupsForUser(mgr): %v", err)
	}
	if len(mgrBackups) != 1 || mgrBackups[0].ID != bProtOwned {
		t.Fatalf("BackupsForUser(mgr) = %+v, want only %s (must exclude previous owner's %s)", mgrBackups, bProtOwned, bProtPrev)
	}

	ownBackups, _, err := repo.BackupsForUser(ctx, srvOwner.ID, api.BackupListOpts{Server: protSrv, Limit: 100})
	if err != nil {
		t.Fatalf("BackupsForUser(owner of the protected server): %v", err)
	}
	if len(ownBackups) != 1 || ownBackups[0].ID != bProtOwned {
		t.Fatalf("BackupsForUser(owner of the protected server) = %+v, want only %s", ownBackups, bProtOwned)
	}
	prevBackups, _, err := repo.BackupsForUser(ctx, prevOwner.ID, api.BackupListOpts{Server: protSrv, Limit: 100})
	if err != nil {
		t.Fatalf("BackupsForUser(previous owner): %v", err)
	}
	if len(prevBackups) != 1 || prevBackups[0].ID != bProtPrev {
		t.Fatalf("BackupsForUser(previous owner) = %+v, want only their own %s", prevBackups, bProtPrev)
	}

	// Claiming/Assigning/Seeding/Deleting clears collaborators cleanly.
	if err := repo.DeleteUser(ctx, mgrUser.ID, "pgint", func(context.Context, string) error { return nil }); err != nil {
		t.Fatalf("DeleteUser(mgr): %v", err)
	}
	if role, err := repo.UserCollaboratorRole(ctx, protSrv, mgrUser.ID); err != nil || role != "" {
		t.Fatalf("deleted user retained collaborator role %q", role)
	}

	if _, err := repo.SetServerProtected(ctx, protSrv, false, owner.ID); err != nil {
		t.Fatal(err)
	}
	newOwner := newUser(t, "user", "no-"+sfx)
	if _, _, err := repo.AssignServer(ctx, protSrv, newOwner.ID, nil, api.ResourceSpec{CPUMilli: 100, MemoryMB: 128, StorageMB: 1}, true); err != nil {
		t.Fatalf("AssignServer(clear collab): %v", err)
	}
	if list, err := repo.ServerCollaborators(ctx, protSrv); err != nil || len(list) != 0 {
		t.Fatalf("AssignServer left %d collaborators, want 0", len(list))
	}

	if _, err := repo.UpsertServerCollaborator(ctx, freeProt, "", opUser.ID, api.CollabRoleOperator, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetServerProtected(ctx, freeProt, false, owner.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.ClaimServer(ctx, freeProt, newOwner.ID); err != nil || !ok {
		t.Fatalf("ClaimServer(unprotected) = %v, %v", ok, err)
	}
	if list, err := repo.ServerCollaborators(ctx, freeProt); err != nil || len(list) != 0 {
		t.Fatalf("ClaimServer left %d collaborators, want 0", len(list))
	}
}

func TestRoleChangeNeedsAPresentCollaborator(t *testing.T) {
	ctx := context.Background()
	owner, friend := newUser(t, "user", "role-owner"), newUser(t, "user", "role-friend")
	name := "role-" + suffix(t)
	seedOwnedServer(t, name, owner.ID, false)
	change := func(from, to string) error {
		_, err := repo.ChangeCollaboratorRole(ctx, name, owner.ID, friend.ID, from, to, owner.ID)
		return err
	}
	requireRole := func(want string) {
		t.Helper()
		if role, err := repo.UserCollaboratorRole(ctx, name, friend.ID); err != nil || role != want {
			t.Fatalf("collaborator role = %q, %v; want %q", role, err, want)
		}
	}

	if _, err := repo.UpsertServerCollaborator(ctx, name, owner.ID, friend.ID, api.CollabRoleManager, owner.ID); err != nil {
		t.Fatalf("UpsertServerCollaborator: %v", err)
	}
	if err := change(api.CollabRoleManager, api.CollabRoleOperator); err != nil {
		t.Fatalf("change of the shown role: %v", err)
	}
	requireRole(api.CollabRoleOperator)

	if err := repo.DeleteServerCollaborator(ctx, name, friend.ID); err != nil {
		t.Fatalf("DeleteServerCollaborator: %v", err)
	}
	if err := change(api.CollabRoleOperator, api.CollabRoleManager); !errors.Is(err, api.ErrCollaboratorChanged) {
		t.Fatalf("role change after the removal = %v, want ErrCollaboratorChanged", err)
	}
	requireRole("")
}

func TestCollaboratorOfTheFormerOwnerIsRefusedAfterAHandover(t *testing.T) {
	ctx := context.Background()
	from, to, friend := newUser(t, "user", "hand-from"), newUser(t, "user", "hand-to"), newUser(t, "user", "hand-friend")
	name := "hand-" + suffix(t)
	seedOwnedServer(t, name, from.ID, false)

	handover, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer handover.Rollback()
	if _, err := handover.Exec(`UPDATE servers SET owner_id = $2 WHERE name = $1`, name, to.ID); err != nil {
		t.Fatal(err)
	}
	added := make(chan error, 1)
	go func() {
		_, err := repo.UpsertServerCollaborator(ctx, name, from.ID, friend.ID, api.CollabRoleManager, from.ID)
		added <- err
	}()
	waitForLockWait(t, "SELECT COALESCE(owner_id, '') FROM servers")
	if err := handover.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-added; !errors.Is(err, api.ErrConflict) {
		t.Fatalf("adding a collaborator behind the handover = %v, want ErrConflict", err)
	}
	if list, err := repo.ServerCollaborators(ctx, name); err != nil || len(list) != 0 {
		t.Fatalf("collaborators of the new owner's server = %+v, %v; want none", list, err)
	}
}
