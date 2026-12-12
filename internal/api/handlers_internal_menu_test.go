package api

import "net/http/httptest"

func internalMenu(api *API) *httptest.ResponseRecorder {
	return do(api.InternalHandler(), "GET", "/api/v1/internal/servers/survival/menu", "", nil)
}
