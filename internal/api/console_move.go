package api

import (
	"context"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
)

const consoleLookupTimeout = 5 * time.Second

// consoleHostsAfter returns the root domain and configured console hostnames a domain or connection task leaves the install on.
func (a *API) consoleHostsAfter(req nodecontrol.Request) (root, panel, admin string) {
	root, panel, admin = a.RootDomain, a.PanelHostname, a.AdminHostname
	switch req.Action {
	case nodecontrol.ActionDomainSet:
		newRoot := strings.ToLower(strings.Trim(strings.TrimSpace(req.Params["domain"]), "."))
		panel, admin = naming.MovedConsoleHosts(root, panel, admin, newRoot)
		root = newRoot
	case nodecontrol.ActionConnectionConfigure:
		if h := strings.TrimSpace(req.Params["panelHost"]); h != "" {
			panel = h
		}
		if h := strings.TrimSpace(req.Params["adminHost"]); h != "" {
			admin = h
		}
	}
	return root, panel, admin
}

// checkConsoleMove refuses a domain or connection change that moves the admin console off the requesting origin unless the caller can reach and sign in to the new one.
func (a *API) checkConsoleMove(r *http.Request, p *Principal, req nodecontrol.Request) error {
	if req.Action != nodecontrol.ActionDomainSet && req.Action != nodecontrol.ActionConnectionConfigure {
		return nil
	}
	root, panel, admin := a.consoleHostsAfter(req)
	if hostIsAdminConsole(r, root, panel, admin) {
		return nil
	}
	newPanel, newAdmin := naming.ConsoleHosts(root, panel, admin)
	if newAdmin == "" {
		return newError(http.StatusConflict, "console_host_missing",
			"no hostname would serve the admin console after this change; set an admin console hostname or a root domain with it")
	}
	if err := a.lookupConsoleHost(r.Context(), newAdmin); err != nil {
		return newError(http.StatusConflict, "console_host_unresolved",
			"%s does not resolve from the control plane; add its DNS record before moving the admin console there", newAdmin)
	}
	oldPanel, _ := naming.ConsoleHosts(a.RootDomain, a.PanelHostname, a.AdminHostname)
	ok, err := a.canSignInAfterMove(r.Context(), p, newPanel == oldPanel)
	if err != nil {
		log.Printf("api: read sign-in factors before a console move (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		return errAuthUnavailable
	}
	if !ok {
		return newError(http.StatusConflict, "console_move_needs_sign_in",
			"set up TOTP or a password first: this session stays on the current address and existing passkeys do not carry over to %s", newAdmin)
	}
	return nil
}

func (a *API) lookupConsoleHost(ctx context.Context, host string) error {
	lookup := a.LookupHost
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	ctx, cancel := context.WithTimeout(ctx, consoleLookupTimeout)
	defer cancel()
	_, err := lookup(ctx, host)
	return err
}

// canSignInAfterMove reports whether p holds a factor that signs in on the moved console; passkeys count only while their relying party, the panel hostname, stays.
func (a *API) canSignInAfterMove(ctx context.Context, p *Principal, panelStays bool) (bool, error) {
	if p.EmailVerified && a.mailer(ctx) != nil {
		return true, nil
	}
	if panelStays {
		creds, err := a.Repo.PasskeyCredentialsForUser(ctx, p.UserID)
		if err != nil {
			return false, err
		}
		if hasVerifiedPasskey(creds) {
			return true, nil
		}
	}
	hasTOTP, err := a.userHasConfirmedTOTP(ctx, p.UserID)
	if err != nil || hasTOTP {
		return hasTOTP, err
	}
	return a.userHasOwnerPassword(ctx, p.UserID, p.Role)
}
