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
		if h, ok := req.Params["panelHost"]; ok {
			panel = strings.TrimSpace(h)
		}
		if h, ok := req.Params["adminHost"]; ok {
			admin = strings.TrimSpace(h)
		}
	}
	return root, panel, admin
}

// checkConsoleMove refuses a domain or connection change that moves the admin console off the requesting origin or invalidates passkeys unless the caller can reach and sign in to the new one.
func (a *API) checkConsoleMove(r *http.Request, p *Principal, req nodecontrol.Request) error {
	if req.Action != nodecontrol.ActionDomainSet && req.Action != nodecontrol.ActionConnectionConfigure {
		return nil
	}
	root, panel, admin := a.consoleHostsAfter(req)
	adminStays := hostIsAdminConsole(r, root, panel, admin)
	panel, admin = naming.ConsoleHosts(root, panel, admin)
	if !adminStays && admin == "" {
		return newError(http.StatusConflict, "console_host_missing",
			"no hostname would serve the admin console after this change; set an admin console hostname or a root domain with it")
	}
	passkeysStay, err := a.passkeysStay(root, panel, admin)
	if err != nil && req.Action == nodecontrol.ActionConnectionConfigure {
		return newError(http.StatusBadRequest, "console_hosts_unrelated", "%v", err)
	}
	if adminStays && passkeysStay {
		return nil
	}
	if !adminStays {
		addrs, err := a.lookupConsoleHost(r.Context(), admin)
		if err != nil {
			return newError(http.StatusConflict, "console_host_unresolved",
				"%s does not resolve from the control plane; add its DNS record before moving the admin console there", admin)
		}
		if a.directAccessAfter(req) && naming.BehindCloudflareProxy(addrs) {
			return newError(http.StatusConflict, "console_host_proxied",
				"%s resolves to Cloudflare's proxy, which does not forward the panel port; set its record to DNS only before moving the admin console there", admin)
		}
	}
	ok, err := a.canSignInAfterMove(r.Context(), p, passkeysStay)
	if err != nil {
		log.Printf("api: read sign-in factors before a console move (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		return errAuthUnavailable
	}
	if !ok {
		return newError(http.StatusConflict, "console_move_needs_sign_in",
			"set up TOTP or a password first: this account would have no way to sign in on %s after the change", admin)
	}
	return nil
}

// passkeysStay reports whether existing passkeys keep working once the consoles are served on panel and admin.
func (a *API) passkeysStay(root, panel, admin string) (bool, error) {
	oldPanel, oldAdmin := naming.ConsoleHosts(a.RootDomain, a.PanelHostname, a.AdminHostname)
	if panel == oldPanel && admin == oldAdmin {
		return true, nil
	}
	current := a.passkeyDomain()
	next, err := naming.PasskeyDomain(current, root, panel, admin)
	return err == nil && next == current, err
}

// directAccessAfter reports whether browsers reach the panel on its own port once req is applied.
func (a *API) directAccessAfter(req nodecontrol.Request) bool {
	if req.Action == nodecontrol.ActionConnectionConfigure {
		return req.Params["mode"] == "local"
	}
	return a.PanelPort != 0
}

func (a *API) lookupConsoleHost(ctx context.Context, host string) ([]string, error) {
	lookup := a.LookupHost
	if lookup == nil {
		lookup = net.DefaultResolver.LookupHost
	}
	ctx, cancel := context.WithTimeout(ctx, consoleLookupTimeout)
	defer cancel()
	return lookup(ctx, host)
}

func (a *API) canSignInAfterMove(ctx context.Context, p *Principal, passkeysStay bool) (bool, error) {
	ok, err := a.signsInByPasskeyOrEmail(ctx, p, passkeysStay)
	if err != nil || ok {
		return ok, err
	}
	hasTOTP, err := a.userHasConfirmedTOTP(ctx, p.UserID)
	if err != nil || hasTOTP {
		return hasTOTP, err
	}
	return a.userHasOwnerPassword(ctx, p.UserID, p.Role)
}
