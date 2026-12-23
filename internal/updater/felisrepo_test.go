package updater

import "testing"

func TestFelisRepoAcceptsOnlyGitHubRepositories(t *testing.T) {
	for _, repoURL := range []string{"", "https://github.com/FelisMC/Felis.git", "git@github.com:FelisMC/Felis.git", "ssh://git@github.com/FelisMC/Felis.git"} {
		r, err := NewFelisRepo(repoURL)
		if err != nil || r.repo != "FelisMC/Felis" {
			t.Errorf("%s: %v, %+v", repoURL, err, r)
		}
	}
	for _, repoURL := range []string{"https://example.com/FelisMC/Felis", "http://github.com/FelisMC/Felis", "https://github.com/FelisMC/Felis?token=secret", "git@github.com:../../bad"} {
		if _, err := NewFelisRepo(repoURL); err == nil {
			t.Errorf("accepted %s", repoURL)
		}
	}
}
