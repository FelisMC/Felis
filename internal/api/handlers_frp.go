package api

import (
	"context"
	"errors"
	"net/http"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
)

// authorizeFrp names a program whose files the caller may work with now.
func (a *API) authorizeFrp(w http.ResponseWriter, r *http.Request) (string, bool) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return "", false
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err == nil && info.Program == nil {
		err = ErrNotFound
	}
	if err != nil {
		writeLookupError(w, r, err)
		return "", false
	}
	return name, true
}

// readFrpConfig returns an empty config and revision while the program has no file yet.
func (a *API) readFrpConfig(ctx context.Context, name string) (frpConfig, string, error) {
	content, sum, err := a.Files.Read(ctx, name, frpConfigFile)
	if errors.Is(err, fileedit.ErrNotFound) {
		return frpConfig{}, "", nil
	}
	if err != nil {
		return nil, "", fileEditError(err)
	}
	config, err := parseFrpConfig(content)
	return config, sum, err
}

func (a *API) handleReadFrp(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFrp(w, r)
	if !ok {
		return
	}
	config, revision, err := a.readFrpConfig(r.Context(), name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	settings, err := config.settings(a.TunnelEntry, revision)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

type writeFrpRequest struct {
	ServerAddr string      `json:"serverAddr"`
	ServerPort int         `json:"serverPort"`
	User       string      `json:"user,omitempty"`
	Token      *string     `json:"token,omitempty"` // absent keeps the stored token, empty removes it
	Tunnels    []frpTunnel `json:"tunnels"`
	Revision   string      `json:"revision"`
}

// handleWriteFrp saves the tunnels; a running client reads them after a restart.
func (a *API) handleWriteFrp(w http.ResponseWriter, r *http.Request) {
	name, ok := a.authorizeFrp(w, r)
	if !ok {
		return
	}
	var body writeFrpRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	settings := &frpSettings{ServerAddr: body.ServerAddr, ServerPort: body.ServerPort, User: body.User, Tunnels: body.Tunnels}
	if err := settings.validate(); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Token != nil && !validFrpText(*body.Token, maxFrpSecret) {
		writeError(w, r, badFrp("the token has at most %d characters on one line", maxFrpSecret))
		return
	}
	saved, err := a.writeFrpConfig(r.Context(), name, settings, body.Token, body.Revision)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "program.frp", name, map[string]any{"server": saved.ServerAddr, "tunnels": saved.Tunnels})
	writeJSON(w, http.StatusOK, saved)
}

func (a *API) writeFrpConfig(ctx context.Context, name string, settings *frpSettings, token *string, revision string) (*frpSettings, error) {
	release, err := a.lockFileWorld(ctx, name, maintenance.KindFileWrite, "wait for the program to stop or finish starting before editing its tunnels")
	if err != nil {
		return nil, err
	}
	defer release()
	config, current, err := a.readFrpConfig(ctx, name)
	if err != nil {
		return nil, err
	}
	if current != revision {
		return nil, newError(http.StatusConflict, "file_changed", "frpc.toml changed since it was read; reload the tunnels before saving")
	}
	if err := config.apply(settings, token, a.TunnelEntry); err != nil {
		return nil, err
	}
	content, err := config.encode()
	if err != nil {
		return nil, err
	}
	sum, err := a.Files.Write(ctx, name, frpConfigFile, content, current, current == "")
	if err != nil {
		return nil, fileEditError(err)
	}
	written, err := parseFrpConfig(content)
	if err != nil {
		return nil, err
	}
	return written.settings(a.TunnelEntry, sum)
}
