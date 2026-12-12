package api

func hasAudit(repo *fakeRepo, action string) bool {
	for _, e := range repo.audits {
		if e.Action == action {
			return true
		}
	}
	return false
}
