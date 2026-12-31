package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

type fakeOwned struct {
	owner     string
	res       ResourceSpec
	claimedAt time.Time
}

func (f *fakeRepo) fakeCaps(userID string) (*QuotaInput, string) {
	if q, ok := f.fakeQuotas[userID]; ok {
		return &QuotaInput{MaxServers: q.MaxServers, MaxCPUMilli: q.MaxCPUMilli, MaxMemoryMB: q.MaxMemoryMB, MaxStorageGB: q.MaxStorageGB}, "user"
	}
	var d selfServiceQuota
	if raw, ok := f.settings[selfServiceQuotaKey]; ok && json.Unmarshal(raw, &d) == nil && d.Enabled {
		return &QuotaInput{MaxServers: d.MaxServers, MaxCPUMilli: d.MaxCPUMilli, MaxMemoryMB: d.MaxMemoryMB, MaxStorageGB: d.MaxStorageGB}, "default"
	}
	return nil, ""
}

func (f *fakeRepo) usage(userID, exclude string) QuotaUsage {
	var u QuotaUsage
	for name, o := range f.owned {
		if o.owner != userID || name == exclude {
			continue
		}
		u.Servers++
		u.CPUMilli += o.res.CPUMilli
		u.MemoryMB += o.res.MemoryMB
		u.StorageMB += o.res.StorageMB
	}
	return u
}

func capFits(limit *int, used, incoming int) bool { return limit == nil || used+incoming <= *limit }

func (f *fakeRepo) SeedOwnedServer(_ context.Context, name, subdomain, userID string, res ResourceSpec) (time.Time, error) {
	caps, source := f.fakeCaps(userID)
	if source == "" {
		return time.Time{}, ErrSelfServiceDisabled
	}
	if caps.MaxCPUMilli != nil && res.CPUMilli <= 0 {
		return time.Time{}, ErrCPUQuotaRequired
	}
	u := f.usage(userID, name)
	if !capFits(caps.MaxServers, u.Servers, 1) || !capFits(caps.MaxCPUMilli, u.CPUMilli, res.CPUMilli) ||
		!capFits(caps.MaxMemoryMB, u.MemoryMB, res.MemoryMB) ||
		(caps.MaxStorageGB != nil && u.StorageMB+res.StorageMB > *caps.MaxStorageGB*1024) {
		return time.Time{}, ErrQuotaExceeded
	}
	if _, exists := f.byName[name]; exists {
		return time.Time{}, ErrServerExists
	}
	if bound, ok := f.aliases[subdomain]; ok && bound != name {
		return time.Time{}, ErrConflict
	}
	now := time.Now().UTC()
	f.owned[name] = fakeOwned{owner: userID, res: res, claimedAt: now}
	f.aliases[subdomain] = name
	f.byName[name] = &ServerRecord{Name: name, OwnerID: userID}
	return now, nil
}

func (f *fakeRepo) SeedProgram(ctx context.Context, name, ownerID string, res ResourceSpec) (time.Time, error) {
	if ownerID == "" {
		f.byName[name] = &ServerRecord{Name: name, Program: true}
		return time.Time{}, nil
	}
	at, err := f.SeedOwnedServer(ctx, name, name, ownerID, res)
	if err == nil {
		f.byName[name].Program = true
	}
	return at, err
}

func (f *fakeRepo) DiscardSeededServer(_ context.Context, name, ownerID string, claimedAt time.Time) error {
	if ownerID != "" {
		o, ok := f.owned[name]
		if !ok || o.owner != ownerID || !o.claimedAt.Equal(claimedAt) {
			return nil
		}
	}
	delete(f.owned, name)
	delete(f.byName, name)
	for sub, bound := range f.aliases {
		if bound == name {
			delete(f.aliases, sub)
		}
	}
	return nil
}

func (f *fakeRepo) SelfServiceState(_ context.Context, userID string) (QuotaState, error) {
	caps, source := f.fakeCaps(userID)
	return QuotaState{Source: source, Limits: caps, Usage: f.usage(userID, "")}, nil
}

// lostAnswerCluster stores the new server but loses the answer to its creation.
type lostAnswerCluster struct {
	*fakeCluster
	readErr error
}

func (c *lostAnswerCluster) CreateServer(ctx context.Context, in CreateServerInput) error {
	if err := c.fakeCluster.CreateServer(ctx, in); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func (c *lostAnswerCluster) GetServer(ctx context.Context, name string) (*ServerInfo, error) {
	if c.readErr != nil {
		return nil, c.readErr
	}
	return c.fakeCluster.GetServer(ctx, name)
}

func TestLostCreateAnswerKeepsTheOwnersServer(t *testing.T) {
	for _, readErr := range []error{nil, errors.New("connection refused")} {
		repo := newFakeRepo()
		seededAt := time.Now()
		repo.owned["island"] = fakeOwned{owner: "u1", claimedAt: seededAt}
		repo.byName["island"] = &ServerRecord{Name: "island", OwnerID: "u1"}
		a := newTestAPI(repo, &lostAnswerCluster{fakeCluster: newFakeCluster(), readErr: readErr})

		err := a.createSeededServer(t.Context(), CreateServerInput{Name: "island", Subdomain: "island"}, "u1", seededAt)
		if rec := repo.byName["island"]; rec == nil || rec.OwnerID != "u1" {
			t.Errorf("read error %v: the server exists in the cluster and its owner's row is gone", readErr)
		}
		if (err != nil) != (readErr != nil) {
			t.Errorf("read error %v: create reported %v", readErr, err)
		}
	}
}

// rivalRepo lets another creation finish after the first one has checked its name and before it reserves it.
type rivalRepo struct {
	*fakeRepo
	rival func()
}

func (r *rivalRepo) SeedOwnedServer(ctx context.Context, name, subdomain, userID string, res ResourceSpec) (time.Time, error) {
	if rival := r.rival; rival != nil {
		r.rival = nil
		rival()
	}
	return r.fakeRepo.SeedOwnedServer(ctx, name, subdomain, userID, res)
}

func TestSimultaneousCreationsGetDifferentAutomaticNames(t *testing.T) {
	repo := &rivalRepo{fakeRepo: newFakeRepo()}
	repo.linked["u1"] = true
	repo.settings[selfServiceQuotaKey] = []byte(`{"enabled":true}`)
	a := newTestAPI(repo, newFakeCluster())
	a.Software, a.RuntimeRegistry = struct{ SoftwareCatalog }{}, "registry.test:5000"
	a.External = staticExternal{p: &Principal{UserID: "u1", Role: "user"}}
	create := func() string {
		w := do(a.ExternalHandler(), "POST", "/api/v1/me/servers",
			`{"displayName":"生存服","software":{"type":"custom","jar":"server.jar"},"memory":"2Gi","storage":"10Gi","acceptEula":true}`, jsonHeader)
		if w.Code != http.StatusCreated {
			t.Errorf("creation answered %d: %s", w.Code, w.Body)
		}
		var created struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &created)
		return created.Name
	}

	var rival string
	repo.rival = func() { rival = create() }
	if first := create(); rival != "server-1" || first != "server-2" {
		t.Errorf("the creations were named %q and %q, want server-1 and server-2", rival, first)
	}
}

func TestAutomaticNameLeavesARecordedServerToItsOwner(t *testing.T) {
	repo := newFakeRepo()
	repo.owners["server-1"] = ServerOwnership{OwnerID: "u2"}
	a := newTestAPI(repo, newFakeCluster())

	name, _, err := a.reserveServerName(t.Context(), "server", "", "", func(string, string) error { return nil })
	if err != nil || name != "server-2" {
		t.Errorf("the new server was named %q (%v), want server-2: server-1 belongs to another account", name, err)
	}
}
