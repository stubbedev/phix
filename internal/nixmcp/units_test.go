package nixmcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestComma(t *testing.T) {
	for in, want := range map[int]string{0: "0", 12: "12", 999: "999", 1234: "1,234", 100000: "100,000", 1234567: "1,234,567", -1234: "-1,234"} {
		if got := comma(in); got != want {
			t.Errorf("comma(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"hello", 10, "hello"},
		{"hello world", 5, "hello..."},
		{"héllo", 2, "h..."},
		{"“man”", 4, "“m..."},
		{"“man”", 2, "..."},
	} {
		if got := truncate(tc.in, tc.n); got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestParseNarInfo(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want narInfo
	}{
		{"StorePath: /nix/store/x-hello\nURL: nar/abc.nar.xz\nCompression: xz\nFileSize: 12345\nNarSize: 67890\n", narInfo{12345, 67890, "xz"}},
		{"Compression: zstd\nFileSize: nope\n", narInfo{-1, -1, "zstd"}},
		{"", narInfo{-1, -1, ""}},
	} {
		got, err := parseNarInfo(strings.NewReader(tc.in))
		if err != nil || got != tc.want {
			t.Errorf("parseNarInfo(%q) = %+v, %v; want %+v", tc.in, got, err, tc.want)
		}
	}
}

func TestStripHTML(t *testing.T) {
	for in, want := range map[string]string{
		"<p>hello <code>world</code></p>": "hello world",
		"plain\n  text":                   "plain text",
		"a &amp; b":                       "a & b",
		"":                                "",
	} {
		if got := stripHTML(in); got != want {
			t.Errorf("stripHTML(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanOptionDesc(t *testing.T) {
	for in, want := range map[string]string{
		"<rendered-html><p>Enable <code>x</code>.</p></rendered-html>": "Enable x.",
		"plain <not> touched": "plain <not> touched",
	} {
		if got := cleanOptionDesc(in); got != want {
			t.Errorf("cleanOptionDesc(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveChannels(t *testing.T) {
	for _, tc := range []struct {
		name      string
		documents map[string]int64
		want      map[string]string
	}{
		{
			name: "newest release is stable",
			documents: map[string]int64{
				"latest-45-nixos-unstable": 158988,
				"latest-46-nixos-25.11":    155783,
				"latest-44-nixos-25.05":    150000,
				"latest-44-nixos-9.10":     1,
			},
			want: map[string]string{
				"unstable": "latest-45-nixos-unstable",
				"25.11":    "latest-46-nixos-25.11",
				"25.05":    "latest-44-nixos-25.05",
				"9.10":     "latest-44-nixos-9.10",
				"stable":   "latest-46-nixos-25.11",
				"beta":     "latest-46-nixos-25.11",
			},
		},
		{
			name: "highest generation wins per channel",
			documents: map[string]int64{
				"latest-46-nixos-unstable": 999999,
				"latest-48-nixos-unstable": 1,
				"latest-46-nixos-25.11":    999999,
				"latest-48-nixos-25.11":    1,
			},
			want: map[string]string{
				"unstable": "latest-48-nixos-unstable",
				"25.11":    "latest-48-nixos-25.11",
				"stable":   "latest-48-nixos-25.11",
				"beta":     "latest-48-nixos-25.11",
			},
		},
		{name: "nothing discovered", documents: map[string]int64{}, want: fallbackChannels},
		{name: "only foreign indexes", documents: map[string]int64{"latest-48-group-manual": 3}, want: fallbackChannels},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveChannels(tc.documents); !maps.Equal(got, tc.want) {
				t.Fatalf("resolveChannels = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDiscoverAvailableProbesOnlyChannelAliases(t *testing.T) {
	s, web, _ := newTestServer(t, map[string]responder{
		esAliasesURL: reply(`[{"alias":"latest-48-nixos-unstable"},{"alias":"latest-48-nixos-26.05"},{"alias":"latest-99-nixos-99.99"},
			{"alias":".kibana"},{"alias":"latest-48-group-manual"},{"alias":"latest-48-nixos-unstable"}]`),
		esURL("latest-48-nixos-unstable", esCountEndpoint): reply(`{"count":100}`),
		esURL("latest-48-nixos-26.05", esCountEndpoint):    reply(`{"count":200}`),
		esURL("latest-99-nixos-99.99", esCountEndpoint):    reply(`{"count":0}`),
	})
	got, err := s.discoverAvailable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{"latest-48-nixos-unstable": 100, "latest-48-nixos-26.05": 200}; !maps.Equal(got, want) {
		t.Fatalf("discovered %v, want %v", got, want)
	}
	for _, req := range web.seen {
		if strings.Contains(req, ".kibana") || strings.Contains(req, "group-manual") {
			t.Fatalf("probed a non-channel alias: %s", req)
		}
	}
	if len(web.seen) != 4 {
		t.Fatalf("made %d requests, want 4 (aliases plus one count per distinct channel alias)", len(web.seen))
	}
}

func TestMemo(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	calls := 0
	var failWith error
	m := newMemo(time.Minute, clock.now, func(context.Context) (int, error) {
		if failWith != nil {
			return 0, failWith
		}
		calls++
		return calls, nil
	})
	steps := []struct {
		advance time.Duration
		fail    error
		want    int
		err     bool
	}{
		{want: 1},
		{advance: 59 * time.Second, want: 1},
		{advance: time.Second, want: 2},
		{advance: time.Minute, fail: errors.New("boom"), want: 2},
	}
	for i, st := range steps {
		clock.t = clock.t.Add(st.advance)
		failWith = st.fail
		got, err := m.get(context.Background())
		if got != st.want || (err != nil) != st.err {
			t.Fatalf("step %d: get = %d, %v; want %d", i, got, err, st.want)
		}
	}
	empty := newMemo(time.Minute, clock.now, func(context.Context) (int, error) { return 0, errors.New("boom") })
	if _, err := empty.get(context.Background()); err == nil {
		t.Fatal("a memo with nothing cached must surface the loader error")
	}
}

func TestFlattenInputs(t *testing.T) {
	data := &flakeArchive{
		Path: "/nix/store/root",
		Inputs: map[string]flakeArchive{
			"nixpkgs": {Path: "/nix/store/nixpkgs"},
			"flake-parts": {
				Path:   "/nix/store/fp",
				Inputs: map[string]flakeArchive{"nixpkgs-lib": {Path: "/nix/store/lib"}},
			},
		},
	}
	want := map[string]string{
		"nixpkgs":                 "/nix/store/nixpkgs",
		"flake-parts":             "/nix/store/fp",
		"flake-parts.nixpkgs-lib": "/nix/store/lib",
	}
	if got := flattenInputs(data, "", map[string]string{}); !maps.Equal(got, want) {
		t.Fatalf("flattenInputs = %v, want %v", got, want)
	}
}

func TestNormalizeNixdevDocname(t *testing.T) {
	for in, want := range map[string]string{
		"tutorials/nix-language":                 "tutorials/nix-language",
		"https://nix.dev/tutorials/nix-language": "tutorials/nix-language",
		"https://nix.dev/tutorials/x.html#frag":  "tutorials/x",
		"/tutorials/nix-language.html":           "tutorials/nix-language",
		"guides/faq?x=1":                         "guides/faq",
		"tutorials%2Fflakes":                     "tutorials/flakes",
	} {
		if got := normalizeNixdevDocname(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUpstreamError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&statusError{status: http.StatusServiceUnavailable}, "Error (SERVICE_ERROR): X API temporarily unavailable"},
		{&statusError{status: http.StatusTeapot}, "Error (API_ERROR): X API error: HTTP 418"},
		{fmt.Errorf("get: %w", context.DeadlineExceeded), "Error (TIMEOUT): X API error: get: context deadline exceeded"},
		{&url.Error{Op: "Get", URL: "https://x", Err: errors.New("refused")}, `Error (API_ERROR): X API error: Get "https://x": refused`},
	} {
		if got := upstreamError("X", tc.err).Error(); got != tc.want {
			t.Errorf("upstreamError(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestToolResultFlagsErrors(t *testing.T) {
	for _, tc := range []struct {
		out     string
		err     error
		text    string
		isError bool
	}{
		{out: "fine", text: "fine"},
		{err: fail(codeNotFound, "gone"), text: "Error (NOT_FOUND): gone", isError: true},
		{err: errors.New("raw"), text: "Error (ERROR): raw", isError: true},
	} {
		res := toolResult(tc.out, tc.err)
		text := res.Content[0].(*mcp.TextContent).Text
		if text != tc.text || res.IsError != tc.isError {
			t.Errorf("toolResult(%q, %v) = %q isError=%v", tc.out, tc.err, text, res.IsError)
		}
	}
}

func TestRootDir(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit string
		roots    staticRoots
		want     string
	}{
		{"explicit wins", "/srv/flake", staticRoots{{URI: "file:///home/me/repo"}}, "/srv/flake"},
		{"file root", "", staticRoots{{URI: "file:///home/me/repo"}}, "/home/me/repo"},
		{"plain path root", "", staticRoots{{URI: "/home/me/other"}}, "/home/me/other"},
		{"no roots", "", nil, currentDir},
	} {
		if got := rootDir(context.Background(), tc.roots, tc.explicit); got != tc.want {
			t.Errorf("%s: rootDir = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParseRootHeaders(t *testing.T) {
	h := http.Header{}
	h.Add("X-Repo-Root", "/a, /b")
	h.Add("Mcp-Root", " file:///c ")
	got := parseRootHeaders(h)
	want := []mcpRoot{{URI: "/a"}, {URI: "/b"}, {URI: "file:///c"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("parseRootHeaders = %v, want %v", got, want)
	}
}

func TestToolsServeOverTheProtocol(t *testing.T) {
	s, _, _ := newTestServer(t, map[string]responder{flakehubAPI + "/search": reply(`[]`)})
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := s.mcpServer().Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 2 || tools.Tools[0].Name != nixToolName || tools.Tools[1].Name != versionsToolName {
		t.Fatalf("tools = %+v", tools.Tools)
	}
	for _, tc := range []struct {
		args    map[string]any
		text    string
		isError bool
	}{
		{map[string]any{"action": "search", "source": "flakehub", "query": "zzz"}, "No flakes found on FlakeHub matching 'zzz'", false},
		{map[string]any{"action": "nope"}, `Error (ERROR): Unknown action: "nope".`, true},
	} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: nixToolName, Arguments: tc.args})
		if err != nil {
			t.Fatal(err)
		}
		text := res.Content[0].(*mcp.TextContent).Text
		if !strings.HasPrefix(text, tc.text) || res.IsError != tc.isError {
			t.Errorf("CallTool(%v) = %q isError=%v", tc.args, text, res.IsError)
		}
	}
}
