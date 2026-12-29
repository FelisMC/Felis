package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/updates"
)

type NodeControl interface {
	List(context.Context) ([]nodecontrol.Task, error)
	Get(context.Context, string) (nodecontrol.Task, error)
	Start(context.Context, nodecontrol.Request, string) (nodecontrol.Task, error)
	Host(context.Context) (json.RawMessage, error)
	Quiet(context.Context, time.Time) error
	Ignore(ctx context.Context, key string, ignored bool) error
	Artifact(context.Context, string) (io.ReadCloser, int64, string, error)
	OffsiteKey(context.Context) (string, error)
}

// limitedNodeControl is a NodeControl that runs only the listed actions.
type limitedNodeControl interface {
	Actions() []nodecontrol.Action
}

func (a *API) handleNodeTasks(w http.ResponseWriter, r *http.Request) {
	if a.NodeControl == nil {
		writeJSON(w, 200, map[string]any{"available": false, "tasks": []nodecontrol.Task{}})
		return
	}
	tasks, err := a.NodeControl.List(r.Context())
	if err != nil {
		writeNodeControlError(w, r, err)
		return
	}
	body := map[string]any{"available": true, "tasks": tasks}
	if limited, ok := a.NodeControl.(limitedNodeControl); ok {
		body["actions"] = limited.Actions()
	}
	writeJSON(w, 200, body)
}

func (a *API) nodeActionRuns(action nodecontrol.Action) bool {
	limited, ok := a.NodeControl.(limitedNodeControl)
	return !ok || slices.Contains(limited.Actions(), action)
}
func (a *API) handleNodeTask(w http.ResponseWriter, r *http.Request) {
	if !a.nodeControlReady(w, r) {
		return
	}
	task, err := a.NodeControl.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeNodeControlError(w, r, err)
		return
	}
	writeJSON(w, 200, task)
}
func (a *API) handleStartNodeTask(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.nodeControlReady(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req nodecontrol.Request
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	a.startNodeTask(w, r, req)
}
func (a *API) handleRetryNodeTask(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.nodeControlReady(w, r) {
		return
	}
	task, err := a.NodeControl.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeNodeControlError(w, r, err)
		return
	}
	if task.State != nodecontrol.TaskStateFailed {
		writeError(w, r, newError(409, "conflict", "only failed node tasks can be retried"))
		return
	}
	if len(task.SecretNames) > 0 {
		writeError(w, r, newError(400, "bad_request", "the credentials of this task (%s) are not kept; start a new task with them",
			strings.Join(task.SecretNames, ", ")))
		return
	}
	a.startNodeTask(w, r, task.Request)
}
func setupAllowedNodeAction(action nodecontrol.Action) bool {
	switch action {
	case nodecontrol.ActionConnectionConfigure, nodecontrol.ActionDomainSet, nodecontrol.ActionDomainCheck, nodecontrol.ActionStorageConfigure:
		return true
	default:
		return false
	}
}

// admitNodeTask checks the request and that this installation runs its action.
func (a *API) admitNodeTask(w http.ResponseWriter, r *http.Request, req nodecontrol.Request) bool {
	if err := req.Validate(); err != nil {
		writeError(w, r, newError(400, "bad_request", "%v", err))
		return false
	}
	if !a.nodeActionRuns(req.Action) {
		writeError(w, r, newError(409, "host_action_unsupported", "this installation does not run %q", req.Action))
		return false
	}
	return true
}

func (a *API) startNodeTask(w http.ResponseWriter, r *http.Request, req nodecontrol.Request) {
	if !a.admitNodeTask(w, r, req) {
		return
	}
	p := principalFromContext(r.Context())
	if p != nil && staffRole(p.Role) && (p.ViaSession || p.APIKey != "") && !p.EmailVerified && !setupAllowedNodeAction(req.Action) {
		hasAlt, err := a.hasNonEmailSignInFactor(r.Context(), p.UserID, p.Role)
		if err != nil {
			writeError(w, r, errAuthUnavailable)
			return
		}
		if !hasAlt {
			writeError(w, r, newError(http.StatusForbidden, "setup_required",
				"owner sign-in enrollment is required before this action is available"))
			return
		}
	}
	if commit := req.Params["commit"]; req.Action == nodecontrol.ActionUpdate && commit != "" {
		if err := a.checkedMainCommit(r.Context(), commit); err != nil {
			writeError(w, r, err)
			return
		}
	}
	if err := a.checkConsoleMove(r, p, req); err != nil {
		writeError(w, r, err)
		return
	}
	task, ok := a.beginNodeTask(w, r, req, p.UserID)
	if !ok {
		return
	}
	a.auditDetail(r, nodeTaskAuditAction(req.Action), nodeTaskTarget(task), nodeTaskAuditDetail(task))
	writeJSON(w, http.StatusAccepted, task)
}

// beginNodeTask starts an admitted task and first saves the default server that a domain change names.
func (a *API) beginNodeTask(w http.ResponseWriter, r *http.Request, req nodecontrol.Request, actor string) (nodecontrol.Task, bool) {
	undo := func() error { return nil }
	if name := req.Params["defaultServer"]; name != "" {
		var err error
		if undo, err = a.setDefaultServer(r.Context(), name); err != nil {
			writeLookupError(w, r, err)
			return nodecontrol.Task{}, false
		}
	}
	task, err := a.NodeControl.Start(r.Context(), req, actor)
	if err != nil {
		if undoErr := undo(); undoErr != nil {
			log.Printf("api: put the player entry policy back (request_id=%s): %v", requestIDFromContext(r.Context()), undoErr)
		}
		writeNodeControlError(w, r, err)
		return nodecontrol.Task{}, false
	}
	return task, true
}

func nodeTaskAuditDetail(t nodecontrol.Task) map[string]any {
	detail := map[string]any{"task": t.ID}
	if name := t.Request.Params["defaultServer"]; name != "" {
		detail["default_server"] = name
	}
	return detail
}

func nodeTaskAuditAction(action nodecontrol.Action) string {
	if nodecontrol.NodeAction(action) {
		return "platform.node." + string(action)
	}
	return "platform.host." + string(action)
}

// nodeTaskTarget names the node or server a task works on, or the task itself for the whole platform.
func nodeTaskTarget(t nodecontrol.Task) string {
	return cmp.Or(t.Request.Name, t.Request.Params["server"], t.ID)
}

// AuditRestoredTask records a finished restore in the audit log it put in place, unless that log already names the task.
func AuditRestoredTask(ctx context.Context, repo Repo, t nodecontrol.Task) error {
	action := nodeTaskAuditAction(t.Request.Action)
	known, err := repo.ListAudit(ctx, AuditQuery{Actions: []string{action}, Keyword: t.ID, Limit: 1})
	if err != nil || len(known) > 0 {
		return err
	}
	e := AuditEntry{Actor: t.Actor, ActorUserID: t.Actor, Source: "internal", Action: action, ServerName: nodeTaskTarget(t),
		Payload: auditPayload(map[string]any{"task": t.ID, "started_at": t.StartedAt, "finished_at": t.FinishedAt, "state": t.State})}
	switch u, err := repo.UserByID(ctx, t.Actor); {
	case err == nil:
		e.Actor = cmp.Or(u.Username, u.ID)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	return repo.Audit(ctx, e)
}

// commandLineActions are the tasks the felis command inside the cluster starts with the ops token.
var commandLineActions = []nodecontrol.Action{nodecontrol.ActionConverge, nodecontrol.ActionApprove, nodecontrol.ActionFence, nodecontrol.ActionDomainCheck, nodecontrol.ActionDomainSet}

// commandLineStarts admits an access change only back to direct access, so the ops token opens no way in through someone else's tunnel or proxy.
func commandLineStarts(req nodecontrol.Request) bool {
	if req.Action == nodecontrol.ActionConnectionConfigure {
		return maps.Equal(req.Params, map[string]string{"mode": "local"})
	}
	return slices.Contains(commandLineActions, req.Action)
}

const commandLineActor = "command-line"

func (a *API) handleInternalNodeTasks(w http.ResponseWriter, r *http.Request) {
	if !a.nodeControlReady(w, r) {
		return
	}
	tasks, err := a.NodeControl.List(r.Context())
	if err != nil {
		writeNodeControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (a *API) handleInternalStartNodeTask(w http.ResponseWriter, r *http.Request) {
	if !a.nodeControlReady(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req nodecontrol.Request
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if !commandLineStarts(req) {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "the command line does not start %q", req.Action))
		return
	}
	if !a.admitNodeTask(w, r, req) {
		return
	}
	task, ok := a.beginNodeTask(w, r, req, commandLineActor)
	if !ok {
		return
	}
	a.auditEntry(r, AuditEntry{Actor: commandLineActor, Source: internalSource(r), Action: nodeTaskAuditAction(req.Action),
		ServerName: nodeTaskTarget(task), Payload: auditPayload(nodeTaskAuditDetail(task))})
	writeJSON(w, http.StatusAccepted, task)
}

func (a *API) nodeControlReady(w http.ResponseWriter, r *http.Request) bool {
	if a.NodeControl == nil {
		writeNodeControlError(w, r, errors.New("node-control not configured"))
		return false
	}
	return true
}

func writeNodeControlError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, nodecontrol.ErrBusy):
		writeError(w, r, newError(409, "node_operation_busy", "a node task is already running"))
	case errors.Is(err, nodecontrol.ErrNotFound):
		writeError(w, r, newError(404, "not_found", "node task not found"))
	case errors.Is(err, nodecontrol.ErrNoOffsiteKey):
		writeError(w, r, newError(404, "not_found", "no off-site key is kept"))
	default:
		log.Printf("api: %s %s: node control (request_id=%s): %v", r.Method, r.URL.Path, requestIDFromContext(r.Context()), err)
		writeError(w, r, newError(503, "node_control_unavailable", "node operations are unavailable; check the felis-api logs"))
	}
}

// Fail closed for starts when the node task records cannot be read.
func NodeMaintenanceGuard(control NodeControl) func(context.Context) error {
	return func(ctx context.Context) error {
		tasks, err := control.List(ctx)
		if err != nil {
			return newError(503, "node_control_unavailable", "node operations are unavailable")
		}
		for _, task := range tasks {
			if task.State != nodecontrol.TaskStateRunning || !nodecontrol.Blocking(task.Request.Action) {
				continue
			}
			if task.Request.Action == nodecontrol.ActionRestoreHost && isRebuildRequest(ctx) {
				continue
			}
			return newError(409, "node_operation_busy", "node maintenance is in progress")
		}
		return nil
	}
}

type rebuildRequestKey struct{}

// rebuildRequest marks the requests a running rebuild sends itself, which its own task must not hold back.
func rebuildRequest(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(context.WithValue(r.Context(), rebuildRequestKey{}, true)))
	}
}

func isRebuildRequest(ctx context.Context) bool {
	marked, _ := ctx.Value(rebuildRequestKey{}).(bool)
	return marked
}

// checkedMainCommit admits only the main commit the last recorded update check found, so the panel cannot install arbitrary code.
func (a *API) checkedMainCommit(ctx context.Context, commit string) error {
	refused := newError(409, "update_target_unchecked",
		"that commit is not the one the last update check found on main; run the check again")
	raw, err := a.Repo.GetSetting(ctx, updates.StatusKey)
	if errors.Is(err, ErrNotFound) {
		return refused
	}
	if err != nil {
		return err
	}
	var rep updates.StatusReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return err
	}
	for _, c := range rep.Components {
		if c.Name == "felis-api" && c.Latest == commit {
			return nil
		}
	}
	return refused
}
