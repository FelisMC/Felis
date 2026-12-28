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

// publishedSnapshotQuery selects the newest successful publish of main; containers.yml pushes the images and the chart.
const publishedSnapshotQuery = "/actions/workflows/containers.yml/runs?branch=main&event=push&status=success&per_page=1"

// PublishedSnapshot returns the full lowercase SHA of the newest commit on main whose images and chart are published.
func (r FelisRepo) PublishedSnapshot(ctx context.Context) (string, error) {
	resp, err := r.github.get(ctx, "/repos/"+r.repo+publishedSnapshotQuery, "application/vnd.github+json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github: read the newest published snapshot: HTTP %d", resp.StatusCode)
	}
	var published struct {
		Runs []struct {
			SHA string `json:"head_sha"`
		} `json:"workflow_runs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&published); err != nil {
		return "", fmt.Errorf("github: decode workflow runs: %w", err)
	}
	if len(published.Runs) == 0 {
		return "", fmt.Errorf("github: %s has no published snapshot", r.repo)
	}
	sha := published.Runs[0].SHA
	if _, err := hex.DecodeString(sha); err != nil || len(sha) != 40 {
		return "", fmt.Errorf("github: the newest published snapshot has no full commit SHA")
	}
	return strings.ToLower(sha), nil
}
