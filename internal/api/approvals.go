package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/authfactor"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/randid"
)

const (
	approvalKeyLabel    = "felis-approval-v1"
	approvalLife        = 24 * time.Hour
	approvalKept        = 7 * 24 * time.Hour
	approvalRunMax      = 5 * time.Minute
	maxPendingApprovals = 10
	maxApprovalBody     = 64 << 10
	maxApprovalAnswer   = 1 << 20
	approvalsShown      = 50
)

var ErrApprovalLimit = errors.New("too many requests of this key wait for approval")

type ApprovalStatus string

const (
	ApprovalPending ApprovalStatus = "pending"
	ApprovalRunning ApprovalStatus = "running"
	ApprovalDone    ApprovalStatus = "done"
	ApprovalFailed  ApprovalStatus = "failed"
	ApprovalDenied  ApprovalStatus = "denied"

	// These two are never stored.
	approvalExpired     ApprovalStatus = "expired"
	approvalInterrupted ApprovalStatus = "interrupted"
)

// Approval is a change that an API key asked for and that runs once the key's owner approves it.
type Approval struct {
	ID          string
	UserID      string
	Key         APIToken
	KeyLive     bool
	Method      string
	Route       string
	Path        string
	RequestHash string
	BodySealed  []byte
	Status      ApprovalStatus
	// ResultStatus and ResultCode are the HTTP status and error code that the approved change ended with.
	ResultStatus int
	ResultCode   string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	DecidedAt    *time.Time
}

func (q *Approval) statusAt(now time.Time) ApprovalStatus {
	switch {
	case q.Status == ApprovalPending && (!q.KeyLive || !q.ExpiresAt.After(now)):
		return approvalExpired
	case q.Status == ApprovalRunning && q.DecidedAt != nil && now.Sub(*q.DecidedAt) > approvalRunMax:
		return approvalInterrupted
	default:
		return q.Status
	}
}

type approvalKeyView struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix"`
	App    string `json:"app,omitempty"`
}

type approvalView struct {
	ID     string          `json:"id"`
	Status ApprovalStatus  `json:"status"`
	Method string          `json:"method"`
	Route  string          `json:"route"`
	Path   string          `json:"path"`
	Key    approvalKeyView `json:"key"`
	// Body is what the request sends, with passwords and other credentials masked.
	Body json.RawMessage `json:"body,omitempty"`
	// Task is the host task that a retry starts again.
	Task *nodecontrol.Request `json:"task,omitempty"`
	// Names gives the usernames of the account IDs in Path and Body.
	Names        map[string]string `json:"names,omitempty"`
	ResultStatus int               `json:"result_status,omitempty"`
	ResultCode   string            `json:"result_code,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	ExpiresAt    time.Time         `json:"expires_at"`
	DecidedAt    *time.Time        `json:"decided_at"`
}

func (q *Approval) view(now time.Time) approvalView {
	return approvalView{
		ID: q.ID, Status: q.statusAt(now), Method: q.Method, Route: q.Route, Path: q.Path,
		Key:          approvalKeyView{Name: q.Key.Name, Prefix: q.Key.Prefix, App: q.Key.App},
		ResultStatus: q.ResultStatus, ResultCode: q.ResultCode,
		CreatedAt: q.CreatedAt, ExpiresAt: q.ExpiresAt, DecidedAt: q.DecidedAt,
	}
}

// approvalTicket tells the caller of a held request where its owner approves it.
type approvalTicket struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

var errNoSecretKey = newError(http.StatusServiceUnavailable, "secret_key_missing",
	"this host has no secret key, so it cannot keep requests for approval or sign in applications")

// approvalBody reads and compacts the request body and refuses one that could mean something else to its approver than to its route.
func approvalBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxApprovalBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return nil, newError(http.StatusRequestEntityTooLarge, "too_large", "request body is larger than %d bytes", tooBig.Limit)
	case err != nil:
		return nil, newError(http.StatusBadRequest, "bad_request", "invalid request body: %v", err)
	case len(bytes.TrimSpace(raw)) == 0:
		return nil, nil
	}
	if err := requireJSONContentType(r); err != nil {
		return nil, err
	}
	var body bytes.Buffer
	if err := json.Compact(&body, raw); err != nil {
		return nil, newError(http.StatusBadRequest, "bad_request", "invalid request body: %v", err)
	}
	if err := checkJSONNames(json.NewDecoder(bytes.NewReader(body.Bytes()))); err != nil {
		return nil, newError(http.StatusBadRequest, "bad_request", "invalid request body: %v", err)
	}
	return body.Bytes(), nil
}

// checkJSONNames refuses names that Go's decoder would match to a field that another reader takes for a different one.
func checkJSONNames(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, nested := tok.(json.Delim)
	if !nested {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if open == '{' {
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := tok.(string)
			folded := strings.ToLower(name)
			if seen[folded] || strings.ContainsFunc(name, func(c rune) bool { return c < 0x20 || c > 0x7e }) {
				return fmt.Errorf("the name %q is repeated or not plain ASCII", name)
			}
			seen[folded] = true
		}
		if err := checkJSONNames(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// keyedSum is an HMAC that no other split of the same text into parts produces.
func keyedSum(key []byte, parts ...string) []byte {
	mac := hmac.New(sha256.New, key)
	for _, part := range parts {
		fmt.Fprintf(mac, "%d:%s", len(part), part)
	}
	return mac.Sum(nil)
}

// requestApproval keeps the request for its key's owner and answers 403 with the address where they decide on it.
func (a *API) requestApproval(w http.ResponseWriter, r *http.Request, rt apiRoute, body []byte) {
	p := principalFromContext(r.Context())
	key := a.derivedKey(approvalKeyLabel)
	if key == nil {
		writeError(w, r, errNoSecretKey)
		return
	}
	now, target := a.now(), r.URL.RequestURI()
	q := &Approval{
		ID: randid.Hex(12), UserID: p.UserID, Key: APIToken{ID: p.KeyID}, Status: ApprovalPending,
		Method: r.Method, Route: rt.Pattern, Path: target, CreatedAt: now, ExpiresAt: now.Add(approvalLife),
		RequestHash: hex.EncodeToString(keyedSum(key, p.KeyID, r.Method, target, string(body))),
	}
	var err error
	if q.BodySealed, err = authfactor.EncryptSecret(key, q.ID, string(body)); err != nil {
		writeError(w, r, err)
		return
	}
	created, err := a.Repo.CreateApproval(r.Context(), q, maxPendingApprovals, now)
	switch {
	case errors.Is(err, ErrApprovalLimit):
		writeError(w, r, newError(http.StatusConflict, "approval_limit",
			"%d requests of this key already wait for approval; have them decided first", maxPendingApprovals))
		return
	case errors.Is(err, ErrNotFound):
		writeError(w, r, errUnauthorized)
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	if created {
		a.auditDetail(r, "approval.request", "", approvalAudit(q))
	}
	held := newError(http.StatusForbidden, "approval_required",
		"nothing has changed yet: the owner of this key has to approve the request in the panel")
	held.approval = &approvalTicket{ID: q.ID, URL: cmp.Or(a.adminURL(), "https://"+r.Host) + "/account/approvals/" + q.ID, ExpiresAt: q.ExpiresAt}
	writeError(w, r, held)
}

func approvalAudit(q *Approval) map[string]any {
	return map[string]any{"id": q.ID, "request": q.Method + " " + q.Path}
}

// handleListApprovals gives a key only what it asked for itself.
func (a *API) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	p, now := principalFromContext(r.Context()), a.now()
	found, err := a.Repo.ListApprovals(r.Context(), p.UserID, p.KeyID, approvalsShown, now)
	if err != nil {
		writeError(w, r, err)
		return
	}
	views := make([]approvalView, len(found))
	for i := range found {
		views[i] = found[i].view(now)
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": views})
}

func (a *API) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	p, now := principalFromContext(r.Context()), a.now()
	q, err := a.Repo.Approval(r.Context(), p.UserID, p.KeyID, r.PathValue("id"), now)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	view := q.view(now)
	if p.ViaSession && view.Status == ApprovalPending {
		if err := a.explainApproval(r, q, &view); err != nil {
			writeError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// explainApproval adds what the approver needs to judge a pending request.
func (a *API) explainApproval(r *http.Request, q *Approval, view *approvalView) error {
	body, err := a.openApproval(q)
	if err != nil {
		return err
	}
	var sent any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &sent); err != nil {
			return err
		}
		if view.Body, err = json.Marshal(maskCredentials(sent)); err != nil {
			return err
		}
	}
	view.Names = a.namedAccounts(r.Context(), q, sent)
	if q.Method+" "+q.Route != retryNodeTaskRoute || a.NodeControl == nil {
		return nil
	}
	id := strings.TrimSuffix(strings.TrimPrefix(q.Path, "/api/v1/settings/node-control/tasks/"), "/retry")
	task, err := a.NodeControl.Get(r.Context(), id)
	if err != nil {
		return nodeControlError(r, err)
	}
	view.Task = &task.Request
	return nil
}

func (a *API) openApproval(q *Approval) ([]byte, error) {
	body, err := authfactor.DecryptSecret(a.derivedKey(approvalKeyLabel), q.ID, q.BodySealed)
	if err != nil {
		return nil, newError(http.StatusConflict, "approval_unreadable",
			"the request cannot be read with this host's secret key; deny it and have it sent again")
	}
	return []byte(body), nil
}

const maskedCredential = "••••••"

// maskCredentials replaces the values of names that hold a credential, at every level.
func maskCredentials(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for name, value := range v {
			if isCredentialName(name) {
				v[name] = maskAll(value)
			} else {
				v[name] = maskCredentials(value)
			}
		}
	case []any:
		for i := range v {
			v[i] = maskCredentials(v[i])
		}
	}
	return v
}

func isCredentialName(name string) bool {
	name = strings.ToLower(name)
	for _, word := range []string{"password", "passphrase", "secret", "token", "private"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// maskAll keeps names, empty values and flags, which tell whether a credential is set or cleared.
func maskAll(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for name, value := range v {
			v[name] = maskAll(value)
		}
		return v
	case nil, bool:
		return v
	case string:
		if v == "" {
			return v
		}
	}
	return maskedCredential
}

// namedAccounts looks up the accounts that a request names in its path or in a field ending in user_id or owner_id.
func (a *API) namedAccounts(ctx context.Context, q *Approval, body any) map[string]string {
	var ids []string
	pattern, path := strings.Split(q.Route, "/"), strings.Split(strings.SplitN(q.Path, "?", 2)[0], "/")
	for i, segment := range pattern {
		if i < len(path) && (segment == "{user_id}" || segment == "{id}" && pattern[i-1] == "users") {
			ids = append(ids, path[i])
		}
	}
	fields, _ := body.(map[string]any)
	for name, value := range fields {
		if id, ok := value.(string); ok && (strings.HasSuffix(name, "user_id") || strings.HasSuffix(name, "owner_id")) {
			ids = append(ids, id)
		}
	}
	names := map[string]string{}
	for _, id := range ids {
		if u, err := a.Repo.UserDetail(ctx, id); err == nil {
			names[id] = u.Username
		}
	}
	return names
}

// handleApprove runs the request as the person who approves it, so their rights at this moment decide.
func (a *API) handleApprove(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	q, ok := a.decideApproval(w, r, ApprovalRunning)
	if !ok {
		return
	}
	r = r.WithContext(context.WithoutCancel(r.Context()))
	var answer *localAnswer
	body, err := a.openApproval(q)
	if err == nil {
		answer, err = a.callRoute(r, q.Method, q.Path, body, maxApprovalAnswer)
	}
	q.Status = ApprovalFailed
	switch {
	case err != nil:
		ae := asAPIError(r, err)
		q.ResultStatus, q.ResultCode = ae.status, ae.code
	default:
		q.ResultStatus, q.ResultCode = answer.status, answer.errorCode()
		if answer.ok() {
			q.Status = ApprovalDone
		}
	}
	if err := a.Repo.FinishApproval(r.Context(), q); err != nil {
		log.Printf("api: record the end of approval %s (request_id=%s): %v", q.ID, requestIDFromContext(r.Context()), err)
	}
	audit := approvalAudit(q)
	audit["key"], audit["status"] = q.Key.Prefix, q.ResultStatus
	a.auditDetail(r, "approval.approve", "", audit)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Approval approvalView `json:"approval"`
		// Answer is what the approved request returned, which only its approver gets to see.
		Answer json.RawMessage `json:"answer,omitempty"`
	}{q.view(a.now()), answerJSON(answer)})
}

func answerJSON(answer *localAnswer) json.RawMessage {
	if answer == nil || answer.cut || !json.Valid(answer.body.Bytes()) {
		return nil
	}
	return answer.body.Bytes()
}

func (a *API) handleDeny(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	q, ok := a.decideApproval(w, r, ApprovalDenied)
	if !ok {
		return
	}
	audit := approvalAudit(q)
	audit["key"] = q.Key.Prefix
	a.auditDetail(r, "approval.deny", "", audit)
	writeJSON(w, http.StatusOK, q.view(a.now()))
}

// decideApproval lets one decision through and answers every later one with 409.
func (a *API) decideApproval(w http.ResponseWriter, r *http.Request, to ApprovalStatus) (*Approval, bool) {
	q, err := a.Repo.DecideApproval(r.Context(), principalFromContext(r.Context()).UserID, r.PathValue("id"), to, a.now())
	switch {
	case errors.Is(err, ErrConflict):
		writeError(w, r, newError(http.StatusConflict, "approval_decided", "the request was already decided, has expired, or its key was revoked"))
		return nil, false
	case err != nil:
		writeLookupError(w, r, err)
		return nil, false
	}
	return q, true
}
