package nixmcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type responder func(req *http.Request, body string) (int, string)

func reply(body string) responder {
	return func(*http.Request, string) (int, string) { return http.StatusOK, body }
}

func replyStatus(status int) responder {
	return func(*http.Request, string) (int, string) { return status, "" }
}

type fakeWeb struct {
	mu     sync.Mutex
	routes map[string]responder
	seen   []string
}

func endpointOf(req *http.Request) string {
	return req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
}

func (w *fakeWeb) Do(req *http.Request) (*http.Response, error) {
	var body string
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = string(b)
	}
	w.mu.Lock()
	w.seen = append(w.seen, req.Method+" "+req.URL.String()+" "+body)
	respond, ok := w.routes[endpointOf(req)]
	w.mu.Unlock()
	if !ok {
		return nil, errors.New("no fixture for " + req.URL.String())
	}
	status, text := respond(req, body)
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text))}, nil
}

type runResult struct {
	stdout, stderr string
	err            error
}

type fakeRunner struct {
	result runResult
	argv   []string
	dir    string
}

func (r *fakeRunner) Run(_ context.Context, dir string, argv []string) ([]byte, []byte, error) {
	r.dir, r.argv = dir, argv
	return []byte(r.result.stdout), []byte(r.result.stderr), r.result.err
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

type staticRoots []mcpRoot

func (r staticRoots) roots(context.Context) []mcpRoot { return r }

const (
	testIndex    = "latest-48-nixos-unstable"
	testRelease  = "latest-48-nixos-26.05"
	unstableHead = "0123456789abcdef0123456789abcdef01234567"
	releaseHead  = "89abcdef0123456789abcdef0123456789abcdef"
)

func esURL(index, endpoint string) string { return nixosAPI + "/" + index + "/" + endpoint }

func channelRoutes() map[string]responder {
	return map[string]responder{
		esAliasesURL:                        reply(`[{"alias":"` + testIndex + `"},{"alias":"` + testRelease + `"},{"alias":".kibana"}]`),
		esURL(testIndex, esCountEndpoint):   reply(`{"count":158988}`),
		esURL(testRelease, esCountEndpoint): reply(`{"count":155783}`),
		githubCommits + "nixos-unstable":    reply(`{"sha":"` + unstableHead + `"}`),
		githubCommits + "nixos-26.05":       reply(`{"sha":"` + releaseHead + `"}`),
	}
}

func newTestServer(t testing.TB, routes ...map[string]responder) (*Server, *fakeWeb, *fakeRunner) {
	t.Helper()
	all := map[string]responder{}
	for _, r := range routes {
		maps.Copy(all, r)
	}
	web := &fakeWeb{routes: all}
	runner := &fakeRunner{}
	clock := &fakeClock{t: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	return New(Effects{HTTP: web, Runner: runner, Now: clock.now}), web, runner
}

func callNix(t testing.TB, s *Server, args map[string]any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return s.call(context.Background(), parseNix, raw, staticRoots{})
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return asToolError(err).Error()
}
