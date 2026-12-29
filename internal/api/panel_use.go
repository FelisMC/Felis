package api

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	panelUseInterval = 30 * time.Second
	panelUseTimeout  = 5 * time.Second
)

// panelUseAreas are the parts of a server's API whose changes count as working on it.
var panelUseAreas = []string{"access", "command", "config", "file", "files"}

func isPanelUse(rt apiRoute) bool {
	path, ok := strings.CutPrefix(rt.Pattern, "/api/v1/servers/{name}/")
	area, _, _ := strings.Cut(path, "/")
	return ok && rt.Method != http.MethodGet && slices.Contains(panelUseAreas, area)
}

// notesPanelUse leaves API keys out, because a script that polls a server would keep it from ever going idle.
func (a *API) notesPanelUse(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		next(rec, r)
		if p := principalFromContext(r.Context()); rec.status < http.StatusMultipleChoices && p != nil && p.APIKey == "" {
			a.notePanelUse(r.Context(), r.PathValue("name"))
		}
	}
}

func (a *API) notePanelUse(ctx context.Context, name string) {
	now := a.now()
	if last, ok := a.panelUses.Load(name); ok && now.Sub(last.(time.Time)) < panelUseInterval {
		return
	}
	a.panelUses.Store(name, now)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), panelUseTimeout)
	defer cancel()
	if err := a.Cluster.NotePanelUse(ctx, name, now); err != nil {
		log.Printf("api: note the use of %s in the panel: %v", name, err)
	}
}
