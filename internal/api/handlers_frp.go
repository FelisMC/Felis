package api

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/maintenance"
)

// authorizeFrp returns an frp client whose files the caller may work with now.
func (a *API) authorizeFrp(w http.ResponseWriter, r *http.Request) (*ServerInfo, bool) {
	name, ok := a.authorizeFileOp(w, r)
	if !ok {
		return nil, false
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	if info.Program == nil || info.Program.Kind != v1alpha1.ProgramFrpc {
		writeError(w, r, newError(http.StatusConflict, "not_frp", "%s does not run the frp client", name))
		return nil, false
	}
	return info, true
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
	info, ok := a.authorizeFrp(w, r)
	if !ok {
		return
	}
	config, revision, err := a.readFrpConfig(r.Context(), info.Name)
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

// frpReach adds what the tunnels need; whoever is not staff keeps the grants an administrator made, which they could not add again.
func frpReach(p *Principal, s *frpSettings, granted v1alpha1.ProgramReach) (v1alpha1.ProgramReach, error) {
	reach := s.reach()
	if !p.IsAdmin() {
		reach.GameEntry = reach.GameEntry || granted.GameEntry
		reach.CIDRs = append(slices.DeleteFunc(reach.CIDRs, func(address string) bool {
			lan, err := v1alpha1.ParseLANPrefix(address)
			return err == nil && lanGranted(granted.CIDRs, lan.String())
		}), granted.CIDRs...)
	}
	return normalizeReach(reach)
}

// handleWriteFrp saves the tunnels and lets the program connect to what they lead to; a running client reads them after a restart.
func (a *API) handleWriteFrp(w http.ResponseWriter, r *http.Request) {
	info, ok := a.authorizeFrp(w, r)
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
	p := principalFromContext(r.Context())
	next := info.Program.DeepCopy()
	reach, err := frpReach(p, settings, info.Program.Reach)
	if err != nil {
		writeError(w, r, err)
		return
	}
	next.Reach = reach
	if err := checkProgram(next); err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.authorizeReach(r.Context(), p, info.Program.Reach, reach); err != nil {
		writeError(w, r, err)
		return
	}
	saved, err := a.writeFrpConfig(r.Context(), info.Name, settings, body.Token, body.Revision)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if err := a.saveProgram(r.Context(), info.Name, info, next, info.Image); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "program.frp", info.Name, map[string]any{"server": saved.ServerAddr, "tunnels": saved.Tunnels, "reach": reach})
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
