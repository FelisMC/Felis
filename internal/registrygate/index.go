package registrygate

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// IndexPathPrefix exposes all manifest revisions, including untagged ones absent from the registry tag API.
const IndexPathPrefix = "/felis/manifests/"

type Index struct {
	Revisions []Revision        `json:"revisions"`
	Tags      map[string]string `json:"tags"`
}

type Revision struct {
	Digest string    `json:"digest"`
	Pushed time.Time `json:"pushed"`
	// Children contains index descendants that pruning must retain with their parent.
	Children []string `json:"children,omitempty"`
}

// maxManifestBytes matches the registry manifest size limit.
const maxManifestBytes = 4 << 20

// manifestChildren finds none for a missing or damaged manifest, which no node can pull anyway; a failed read is an error.
func manifestChildren(root, hex string) ([]string, error) {
	f, err := os.Open(filepath.Join(root, "docker", "registry", "v2", "blobs", "sha256", hex[:2], hex, "data"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxManifestBytes))
	if err != nil {
		return nil, err
	}
	// Detect indices by manifests, since OCI permits an omitted mediaType.
	var m struct {
		Manifests []struct {
			Digest string `json:"digest"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, nil
	}
	var out []string
	for _, c := range m.Manifests {
		if digestRE.MatchString(c.Digest) {
			out = append(out, c.Digest)
		}
	}
	return out, nil
}

var repoNameRE = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|[-]*)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|[-]*)[a-z0-9]+)*)*$`)

var hexDigestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (g *Gate) serveIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		return
	}
	if g.DataDir == "" {
		writeError(w, http.StatusNotFound, "UNSUPPORTED", "this gate does not mount the registry data")
		return
	}
	repo := strings.TrimPrefix(r.URL.Path, IndexPathPrefix)
	if r.URL.RawPath != "" || !repoNameRE.MatchString(repo) {
		writeError(w, http.StatusBadRequest, "NAME_INVALID", "invalid repository name")
		return
	}
	idx, err := ReadIndex(g.DataDir, repo)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(idx)
}

// ReadIndex returns an empty index for an absent repository.
func ReadIndex(root, repo string) (*Index, error) {
	if !repoNameRE.MatchString(repo) {
		return nil, errors.New("invalid repository name")
	}
	base := filepath.Join(root, "docker", "registry", "v2", "repositories", filepath.FromSlash(repo), "_manifests")
	idx := &Index{Revisions: []Revision{}, Tags: map[string]string{}}

	revDir := filepath.Join(base, "revisions", "sha256")
	entries, err := os.ReadDir(revDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !hexDigestRE.MatchString(e.Name()) {
			continue
		}
		// Deleted manifests retain directories but lose their revision links.
		st, err := os.Stat(filepath.Join(revDir, e.Name(), "link"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		children, err := manifestChildren(root, e.Name())
		if err != nil {
			return nil, err
		}
		idx.Revisions = append(idx.Revisions, Revision{Digest: "sha256:" + e.Name(), Pushed: st.ModTime().UTC(), Children: children})
	}
	sort.Slice(idx.Revisions, func(i, j int) bool { return idx.Revisions[i].Digest < idx.Revisions[j].Digest })

	tagDir := filepath.Join(base, "tags")
	tags, err := os.ReadDir(tagDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range tags {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(tagDir, e.Name(), "current", "link"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if d := strings.TrimSpace(string(b)); digestRE.MatchString(d) {
			idx.Tags[e.Name()] = d
		}
	}
	return idx, nil
}
