package updater

import (
	"net/http/httptest"
)

func newTestGitHub(srv *httptest.Server) github {
	return github{
		baseURL:   srv.URL,
		userAgent: "felis-updater/0.1",
		hc:        srv.Client(),
	}
}
