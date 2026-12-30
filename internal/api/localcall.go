package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const localCallTimeout = 2 * time.Minute

// entityHeaders describe the outer request's body and answer, so a call made on its behalf drops them.
var entityHeaders = []string{
	"Accept", "Accept-Encoding", "Content-Encoding", "Content-Length", "Content-Type", "Expect", "If-Match", "If-Modified-Since",
	"If-None-Match", "If-Range", "If-Unmodified-Since", "Last-Event-Id", "Origin", "Range", "Trailer", "Transfer-Encoding",
}

var errAnswerCutShort = errors.New("the route ended its answer early")

// localAnswer keeps the first limit bytes of what a route answers.
type localAnswer struct {
	status int
	header http.Header
	body   bytes.Buffer
	limit  int
	cut    bool
}

func (l *localAnswer) Header() http.Header { return l.header }

func (l *localAnswer) WriteHeader(status int) {
	if l.status == 0 {
		l.status = status
	}
}

func (l *localAnswer) Write(p []byte) (int, error) {
	l.WriteHeader(http.StatusOK)
	kept := p[:min(len(p), l.limit-l.body.Len())]
	l.cut = l.cut || len(kept) < len(p)
	l.body.Write(kept)
	return len(p), nil
}

func (l *localAnswer) ok() bool { return l.status < http.StatusMultipleChoices }

// errorCode is the code of a refused request, or "" when the answer names none.
func (l *localAnswer) errorCode() string {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if l.ok() || json.Unmarshal(l.body.Bytes(), &body) != nil {
		return ""
	}
	return body.Error.Code
}

// callRoute runs a signed-in route for the caller of r, with every check that a request from outside passes after signing in.
func (a *API) callRoute(r *http.Request, method, target string, body []byte, limit int) (*localAnswer, error) {
	routes, ok := r.Context().Value(ctxKeyRoutes).(http.Handler)
	if !ok {
		return nil, errors.New("the request did not come through the signed-in routes")
	}
	u, err := url.ParseRequestURI(target)
	if err != nil {
		return nil, fmt.Errorf("request target: %w", err)
	}
	ctx, cancel := context.WithTimeout(r.Context(), localCallTimeout)
	defer cancel()
	call := r.Clone(ctx)
	call.Method, call.URL, call.RequestURI = method, u, target
	call.TransferEncoding, call.Trailer = nil, nil
	for _, name := range entityHeaders {
		call.Header.Del(name)
	}
	if len(body) > 0 {
		call.Header.Set("Content-Type", "application/json")
	}
	call = withBody(call, body)
	answer := &localAnswer{header: http.Header{}, limit: limit}
	return answer, serveLocal(routes, answer, call)
}

func serveLocal(routes http.Handler, answer *localAnswer, r *http.Request) (err error) {
	defer func() {
		// The routes recover from every other panic themselves.
		if recover() != nil {
			err = errAnswerCutShort
		}
	}()
	routes.ServeHTTP(answer, r)
	answer.WriteHeader(http.StatusOK)
	return nil
}

func withBody(r *http.Request, body []byte) *http.Request {
	c := r.WithContext(r.Context())
	c.Body, c.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return c
}
