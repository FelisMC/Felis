package api

import (
	"context"
	"encoding/json"
	"time"

	"felis.lolicon.best/internal/software"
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

// fakeCatalog offers fixed Paper and vanilla builds on Java 21, including a release candidate.
type fakeCatalog struct{ err error }

func (c fakeCatalog) Versions(_ context.Context, t software.Type) ([]software.Version, error) {
	if c.err != nil {
		return nil, c.err
	}
	return []software.Version{{ID: "1.21.5-rc1"}, {ID: "1.21.4", Stable: true}}, nil
}

func (c fakeCatalog) Builds(_ context.Context, t software.Type, mc string) ([]software.Build, error) {
	return []software.Build{{ID: "232", Stable: true, Recommended: true}, {ID: "231", Stable: true}}, nil
}

func (c fakeCatalog) RequiredJava(context.Context, software.Type, string) (int, error) {
	return 21, nil
}

func (c fakeCatalog) ForwardingFor(_ context.Context, s software.Spec) (string, error) {
	if s.Type == software.Vanilla {
		return software.ForwardingNone, nil
	}
	return software.ForwardingVelocity, nil
}

const runtimeRegistry = "registry.felis.svc:5000"

// newSelfServiceAPI supplies a linked u1 and a configured software catalog.
func newSelfServiceAPI() (*API, *fakeRepo, *fakeCluster) {
	repo := newFakeRepo()
	cl := newFakeCluster()
	a := newTestAPI(repo, cl)
	a.Software = fakeCatalog{}
	a.RuntimeRegistry = runtimeRegistry
	a.External = staticExternal{p: &Principal{UserID: "u1", Email: "player@example.net", Role: "user"}}
	repo.linked["u1"] = true
	return a, repo, cl
}

func enableDefaultQuota(repo *fakeRepo, servers, memoryMB int) {
	raw, _ := json.Marshal(selfServiceQuota{Enabled: true, MaxServers: &servers, MaxMemoryMB: &memoryMB})
	repo.settings[selfServiceQuotaKey] = raw
}

func selfCreate(a *API, name, memory string) (int, string, string) {
	body := `{"name":"` + name + `","subdomain":"` + name + `","memory":"` + memory + `","storage":"10Gi",` +
		`"software":{"type":"paper","minecraftVersion":"1.21.4"},"acceptEula":true}`
	w := do(a.ExternalHandler(), "POST", "/api/v1/me/servers", body, nil)
	code := ""
	if w.Code >= 400 {
		var raw map[string]map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &raw)
		code = raw["error"]["code"]
	}
	return w.Code, code, w.Body.String()
}
