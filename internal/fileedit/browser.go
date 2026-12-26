package fileedit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/podnet"
	"felis.lolicon.best/internal/randid"
)

// Browse reuses Execute but independently refuses mutating commands from its peer.
func Browse(ctx context.Context, worldRoot, url, token string) error {
	if token == "" {
		return fmt.Errorf("fileedit: browser token is required")
	}
	client := &http.Client{Timeout: browserIdle + 30*time.Second, Transport: podnet.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	answer := BrowseAnswer{}
	lastContact := time.Now()
	for {
		body, err := json.Marshal(answer)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			// A restarting felis-api drops the exchange; once it answers again it no longer knows this session.
			if ctx.Err() != nil || time.Since(lastContact) > browserIdle {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		lastContact = time.Now()
		if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			return nil
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return fmt.Errorf("fileedit: browser exchange returned %s", resp.Status)
		}
		var command BrowseCommand
		err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&command)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if command.Op != OpList && command.Op != OpRead && command.Op != OpSearch && command.Op != OpExtensions && command.Op != OpPaperGlobalRead && command.Op != OpLogTail {
			return fmt.Errorf("fileedit: browser refused operation %q", command.Op)
		}
		res, err := Execute(worldRoot, Request{Op: command.Op, Path: command.Path, Query: command.Query, Cursor: command.Cursor})
		answer = BrowseAnswer{ID: command.ID}
		if err != nil {
			answer.Error = err.Error()
			continue
		}
		answer.Result, err = json.Marshal(res)
		if err != nil {
			return err
		}
	}
}

const (
	BrowserTokenEnv = "FELIS_FILE_BROWSER_TOKEN"
	BrowserRoute    = "/api/v1/internal/file-browser/"
	browserIdle     = 45 * time.Second
	browserConnect  = 60 * time.Second
	browserLifetime = 4 * time.Minute
	browserWatch    = time.Second
	maxBrowsers     = 4
)

var (
	errBrowserFull   = errors.New("fileedit: browser capacity reached")
	errBrowserClosed = errors.New("fileedit: browser closed before returning a result")
)

// Browser reuses a read-only Job per world over the internal API without additional inbound ports or RBAC.
type Browser struct {
	BaseURL  string
	mu       sync.Mutex
	sessions map[string]*browseSession
	ended    map[string]endedSession
}

// endedSession lets the worker of a closed session learn, with its own token only, that it may exit cleanly.
type endedSession struct {
	tokenHash [sha256.Size]byte
	at        time.Time
}

type BrowseCommand struct {
	ID     string `json:"id"`
	Op     string `json:"op"`
	Path   string `json:"path"`
	Query  string `json:"query,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type BrowseAnswer struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type browseSession struct {
	id, key   string
	tokenHash [sha256.Size]byte
	commands  chan BrowseCommand
	answers   chan BrowseAnswer
	serial    chan struct{}
	done      chan struct{}
	// reason is what waiting callers get; it is settled before done closes.
	reason    error
	once      sync.Once
	timer     *time.Timer
	expires   time.Time
	mu        sync.Mutex
	connected bool
	pending   string
}

func (b *Browser) close(s *browseSession) { b.end(s, errBrowserClosed) }

func (b *Browser) end(s *browseSession, reason error) {
	b.mu.Lock()
	b.endLocked(s)
	b.mu.Unlock()
	s.once.Do(func() {
		s.reason = reason
		if s.timer != nil {
			s.timer.Stop()
		}
		close(s.done)
	})
}

func (b *Browser) find(id string) *browseSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.findLocked(id)
}

func (b *Browser) findLocked(id string) *browseSession {
	for _, s := range b.sessions {
		if s.id == id {
			return s
		}
	}
	return nil
}

func (b *Browser) session(ctx context.Context, p JobParams, start func(context.Context, JobParams) error) (*browseSession, error) {
	key := strings.Join([]string{p.Namespace, p.Server, p.WorldPVC, p.NodeName, p.Image}, "\x00")
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sessions[key]; s != nil {
		return s, nil
	}
	if len(b.sessions) >= maxBrowsers {
		return nil, errBrowserFull
	}
	token := randid.Hex(32)
	s := &browseSession{id: p.OpID, key: key, tokenHash: sha256.Sum256([]byte(token)), reason: errBrowserClosed,
		commands: make(chan BrowseCommand, 1), answers: make(chan BrowseAnswer, 1), serial: make(chan struct{}, 1), done: make(chan struct{})}
	if b.sessions == nil {
		b.sessions = make(map[string]*browseSession)
	}
	b.sessions[key] = s
	p.BrowserURL, p.BrowserToken = strings.TrimRight(b.BaseURL, "/")+BrowserRoute+s.id, token
	p.Deadline = browserLifetime
	if err := start(ctx, p); err != nil {
		delete(b.sessions, key)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		b.endLocked(s)
		return nil, err
	}
	s.expires = time.Now().Add(browserLifetime)
	s.timer = time.AfterFunc(browserConnect, func() { b.close(s) })
	return s, nil
}

func (b *Browser) endLocked(s *browseSession) {
	if b.sessions[s.key] == s {
		delete(b.sessions, s.key)
	}
	now := time.Now()
	for id, e := range b.ended {
		if now.Sub(e.at) > browserLifetime {
			delete(b.ended, id)
		}
	}
	if b.ended == nil {
		b.ended = make(map[string]endedSession)
	}
	b.ended[s.id] = endedSession{tokenHash: s.tokenHash, at: now}
}

// Run repeats a read once on a new session when the shared one ended under it.
func (b *Browser) Run(ctx context.Context, p JobParams, start func(context.Context, JobParams) error) ([]byte, error) {
	payload, err := b.exchange(ctx, p, start)
	if errors.Is(err, errBrowserClosed) && ctx.Err() == nil {
		p.OpID = randid.Hex(8)
		payload, err = b.exchange(ctx, p, start)
	}
	if errors.Is(err, errBrowserClosed) {
		return nil, fmt.Errorf("%w: %w", ErrInterrupted, err)
	}
	return payload, err
}

func (b *Browser) exchange(ctx context.Context, p JobParams, start func(context.Context, JobParams) error) ([]byte, error) {
	s, err := b.session(ctx, p, start)
	if err != nil {
		return nil, err
	}
	select {
	case s.serial <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, s.reason
	}
	s.mu.Lock()
	s.pending = p.OpID
	s.mu.Unlock()
	select {
	case s.commands <- BrowseCommand{ID: p.OpID, Op: p.Op, Path: p.Path, Query: p.Query, Cursor: p.Cursor}:
	case <-ctx.Done():
		<-s.serial
		return nil, ctx.Err()
	case <-s.done:
		<-s.serial
		return nil, s.reason
	}
	select {
	case answer := <-s.answers:
		<-s.serial
		if answer.Error != "" {
			return nil, fmt.Errorf("fileedit: browser read: %s", answer.Error)
		}
		return answer.Result, nil
	case <-ctx.Done():
		b.abandon(s)
		return nil, ctx.Err()
	case <-s.done:
		<-s.serial
		return nil, s.reason
	}
}

// abandon keeps the session for its other callers once the one waiting for an answer has left.
func (b *Browser) abandon(s *browseSession) {
	select {
	case <-s.commands:
		<-s.serial
		return
	default:
	}
	go func() {
		defer func() { <-s.serial }()
		select {
		case <-s.answers:
		case <-s.done:
		case <-time.After(browserIdle):
			b.close(s)
		}
	}()
}

// ServeHTTP authenticates each worker with a world-scoped token and long-polls its next command.
func (b *Browser) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, BrowserRoute)
	b.mu.Lock()
	s := b.findLocked(id)
	ended, wasEnded := b.ended[id]
	b.mu.Unlock()
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(token))
	if s == nil && wasEnded && bearer && subtle.ConstantTimeCompare(sum[:], ended.tokenHash[:]) == 1 {
		w.WriteHeader(http.StatusGone)
		return
	}
	if s == nil || !bearer || subtle.ConstantTimeCompare(sum[:], s.tokenHash[:]) != 1 {
		http.Error(w, "unknown browser", http.StatusNotFound)
		return
	}
	var answer BrowseAnswer
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLogBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&answer); err != nil {
		http.Error(w, "invalid result", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	valid := !s.connected && answer.ID == "" || s.connected && answer.ID != "" && answer.ID == s.pending
	if valid {
		if !s.connected && s.timer.Stop() {
			s.timer.Reset(time.Until(s.expires))
		}
		s.connected = true
		if answer.ID != "" {
			s.pending = ""
		}
	}
	s.mu.Unlock()
	if !valid {
		http.Error(w, "unexpected result", http.StatusConflict)
		return
	}
	if answer.ID != "" {
		select {
		case s.answers <- answer:
		case <-s.done:
			w.WriteHeader(http.StatusGone)
			return
		}
	}
	timer := time.NewTimer(browserIdle)
	defer timer.Stop()
	select {
	case command := <-s.commands:
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(command); err != nil {
			b.close(s)
		}
	case <-timer.C:
		b.close(s)
		w.WriteHeader(http.StatusNoContent)
	case <-s.done:
		w.WriteHeader(http.StatusNoContent)
	case <-r.Context().Done():
		b.close(s)
	}
}
