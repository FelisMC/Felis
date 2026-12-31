package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/software"
)

const (
	// maxModTagsBytes keeps the packet that carries the names of all servers within what the game accepts.
	maxModTagsBytes = 1 << 20
	modEntryBytes   = 512             // the proxy gives a registry entry content that it copies from another
	modTagRetry     = 5 * time.Minute // after a failed scan
)

// ModTagSweep keeps a list of the tags and registry entries that each server's mods define.
type ModTagSweep struct {
	Cluster interface {
		ListServers(ctx context.Context) ([]ServerInfo, error)
	}
	Files interface {
		ModTags(ctx context.Context, server string) (map[string][]string, error)
	}
	Changes func(ctx context.Context) (map[string]time.Time, error)
	Repo    *PGRepo
	seen    map[string]modTagState
}

type modTagState struct {
	running bool // at the last pass; a start may install a loader or a mod
	retryAt time.Time
}

func (s *ModTagSweep) Run(ctx context.Context) error {
	servers, err := s.Cluster.ListServers(ctx)
	if err != nil {
		return err
	}
	changes, err := s.Changes(ctx)
	if err != nil {
		return err
	}
	read, err := s.Repo.ModTagsReadAt(ctx)
	if err != nil {
		return err
	}
	before := s.seen
	s.seen = map[string]modTagState{}
	var errs []error
	for i := range servers {
		name := servers[i].Name
		if !mayNeedModTags(servers[i].Software) || servers[i].ReaperExempt || servers[i].Program != nil {
			continue
		}
		s.seen[name] = before[name]
		if time.Now().Before(before[name].retryAt) {
			continue
		}
		last, known := read[name]
		started := servers[i].Ready && !before[name].running
		if !known || started || !changes[name].Before(last) {
			if err := s.read(ctx, name); err != nil {
				s.seen[name] = modTagState{retryAt: time.Now().Add(modTagRetry)}
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
				continue
			}
		}
		s.seen[name] = modTagState{running: servers[i].Ready}
	}
	return errors.Join(errs...)
}

func (s *ModTagSweep) read(ctx context.Context, server string) error {
	at := time.Now().UTC().Truncate(time.Second) // like the end of a file Job
	tags, err := s.Files.ModTags(ctx, server)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.Repo.SaveModTags(ctx, server, tags, at)
}

// mayNeedModTags includes a server image, whose version is unknown.
func mayNeedModTags(s *ServerSoftware) bool {
	if s == nil {
		return true
	}
	switch software.Type(s.Type) {
	case software.Paper, software.Purpur, software.Vanilla:
		return false
	default:
		return s.MinecraftVersion == "" || software.NeedsModTags(s.MinecraftVersion)
	}
}

type modTagsView struct {
	Revision string              `json:"revision"`
	Tags     map[string][]string `json:"tags,omitempty"`
}

// handleModTags leaves the tags out when the proxy already has this revision.
func (a *API) handleModTags(w http.ResponseWriter, r *http.Request) {
	servers, err := a.Repo.ModTags(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	tags := mergeModTags(servers)
	encoded, err := json.Marshal(tags)
	if err != nil {
		writeError(w, r, err)
		return
	}
	sum := sha256.Sum256(encoded)
	view := modTagsView{Revision: hex.EncodeToString(sum[:8]), Tags: tags}
	if r.URL.Query().Get("known") == view.Revision {
		view.Tags = nil
	}
	writeJSON(w, http.StatusOK, view)
}

func mergeModTags(servers []map[string][]string) map[string][]string {
	merged := map[string][]string{}
	seen := map[string]bool{}
	size := 0
	for _, tags := range servers {
		for _, folder := range slices.Sorted(maps.Keys(tags)) {
			extra := modEntryBytes
			if strings.HasPrefix(folder, "tags/") {
				extra = 0
			}
			for _, name := range tags[folder] {
				key := folder + " " + name
				if seen[key] || size+len(name)+extra > maxModTagsBytes {
					continue
				}
				seen[key] = true
				size += len(name) + extra
				merged[folder] = append(merged[folder], name)
			}
		}
	}
	for _, names := range merged {
		slices.Sort(names)
	}
	return merged
}

// ModTagsReadAt tells when the tags of each live server were last read.
func (p *PGRepo) ModTagsReadAt(ctx context.Context) (map[string]time.Time, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT t.server_name, t.read_at FROM server_mod_tags t JOIN servers s ON s.name = t.server_name WHERE s.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var name string
		var at time.Time
		if err := rows.Scan(&name, &at); err != nil {
			return nil, err
		}
		out[name] = at
	}
	return out, rows.Err()
}

func (p *PGRepo) SaveModTags(ctx context.Context, server string, tags map[string][]string, readAt time.Time) error {
	if tags == nil {
		tags = map[string][]string{}
	}
	encoded, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx,
		`INSERT INTO server_mod_tags (server_name, tags, read_at)
		 SELECT name, $2::jsonb, $3 FROM servers WHERE name = $1 AND deleted_at IS NULL
		 ON CONFLICT (server_name) DO UPDATE SET tags = EXCLUDED.tags, read_at = EXCLUDED.read_at`,
		server, string(encoded), readAt)
	return err
}

func (p *PGRepo) ModTags(ctx context.Context) ([]map[string][]string, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT t.tags FROM server_mod_tags t JOIN servers s ON s.name = t.server_name
		 WHERE s.deleted_at IS NULL AND t.tags <> '{}'::jsonb ORDER BY t.read_at DESC, t.server_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string][]string
	for rows.Next() {
		var encoded []byte
		if err := rows.Scan(&encoded); err != nil {
			return nil, err
		}
		var tags map[string][]string
		if err := json.Unmarshal(encoded, &tags); err != nil {
			return nil, err
		}
		out = append(out, tags)
	}
	return out, rows.Err()
}
