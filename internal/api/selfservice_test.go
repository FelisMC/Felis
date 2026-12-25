package api

import (
	"context"
	"encoding/json"
	"errors"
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
