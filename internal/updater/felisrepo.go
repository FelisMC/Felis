package updater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var githubRepoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// FelisRepo is the GitHub repository a development build compares itself with.
type FelisRepo struct {
	github github
	repo   string
}

func NewFelisRepo(repoURL string) (FelisRepo, error) {
	repo := officialRepo
	if repoURL != "" {
		if strings.HasPrefix(repoURL, "git@github.com:") {
			repo = strings.TrimPrefix(repoURL, "git@github.com:")
		} else {
			u, err := url.Parse(repoURL)
			if err != nil || u.Hostname() != "github.com" || (u.Scheme != "https" && u.Scheme != "ssh") || u.RawQuery != "" || u.Fragment != "" {
				return FelisRepo{}, fmt.Errorf("FELIS_REPO_URL must name a GitHub repository over HTTPS or SSH")
			}
			repo = strings.TrimPrefix(u.Path, "/")
		}
		repo = strings.TrimSuffix(strings.TrimSuffix(repo, "/"), ".git")
		if !githubRepoPattern.MatchString(repo) || strings.Contains(repo, "..") {
			return FelisRepo{}, fmt.Errorf("FELIS_REPO_URL must name a GitHub owner/repository")
		}
	}
	return FelisRepo{github: newGitHub(), repo: repo}, nil
}

// Head returns the full lowercase SHA of the newest commit on branch.
func (r FelisRepo) Head(ctx context.Context, branch string) (string, error) {
	resp, err := r.github.get(ctx, "/repos/"+r.repo+"/commits/"+url.PathEscape(branch), "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github: read the newest commit on %q: HTTP %d", branch, resp.StatusCode)
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commit); err != nil {
		return "", fmt.Errorf("github: decode commit: %w", err)
	}
	if _, err := hex.DecodeString(commit.SHA); err != nil || len(commit.SHA) != 40 {
		return "", fmt.Errorf("github: %q did not resolve to a full commit SHA", branch)
	}
	return strings.ToLower(commit.SHA), nil
}
