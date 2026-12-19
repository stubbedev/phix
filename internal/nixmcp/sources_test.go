package nixmcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stubbedev/phix/internal/ui"
)

type sourceCase struct {
	name   string
	args   map[string]any
	routes map[string]responder
	want   string
	err    string
}

func runSourceCases(t *testing.T, cases []sourceCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newTestServer(t, channelRoutes(), tc.routes)
			got, err := callNix(t, s, tc.args)
			if errText(err) != tc.err {
				t.Fatalf("error = %q, want %q", errText(err), tc.err)
			}
			if got != tc.want {
				t.Fatalf("output:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func byBody(cases map[string]string, fallback string) responder {
	return func(_ *http.Request, body string) (int, string) {
		for needle, resp := range cases {
			if strings.Contains(body, needle) {
				return http.StatusOK, resp
			}
		}
		return http.StatusOK, fallback
	}
}

const (
	packageHits = `{"hits":{"total":{"value":2},"hits":[
		{"_source":{"package_pname":"firefox","package_attr_name":"firefox","package_pversion":"133.0","package_description":"Web browser","package_homepage":["https://firefox.com"],"package_license_set":["MPL-2.0"],"package_programs":["firefox"]}},
		{"_source":{"package_pname":"firefox","package_attr_name":"firefox-esr","package_pversion":"128.5","package_description":"Web browser ESR","package_homepage":"https://esr.example","package_programs":["Firefox","firefox-esr"]}}]}}`
	pnameHits = `{"hits":{"total":{"value":2},"hits":[
		{"_source":{"package_pname":"firefox","package_attr_name":"firefox-esr","package_pversion":"128.5"}},
		{"_source":{"package_pname":"firefox","package_attr_name":"firefox-bin","package_pversion":"133.0"}}]}}`
	noHits     = `{"hits":{"total":{"value":0},"hits":[]}}`
	optionHits = `{"hits":{"total":{"value":1},"hits":[{"_source":{"option_name":"services.nginx.enable","option_type":"boolean",
		"option_description":"<rendered-html><p>Whether to enable <code>Nginx</code>.</p></rendered-html>","option_default":"false","option_example":"true"}}]}}`
)

func TestNixOSSource(t *testing.T) {
	search := esURL(testIndex, esSearchEndpoint)
	count := esURL(testIndex, esCountEndpoint)
	runSourceCases(t, []sourceCase{
		{
			name:   "search packages",
			args:   map[string]any{"action": "search", "query": "firefox"},
			routes: map[string]responder{search: reply(packageHits)},
			want:   "Found 2 packages matching 'firefox':\n\n* firefox (133.0)\n  Web browser\n\n* firefox-esr (128.5)\n  Web browser ESR",
		},
		{
			name:   "search programs",
			args:   map[string]any{"action": "search", "query": "firefox", "type": "programs"},
			routes: map[string]responder{search: reply(packageHits)},
			want:   "Found 2 programs matching 'firefox':\n\n* firefox (provided by firefox)\n\n* Firefox (provided by firefox)",
		},
		{
			name:   "search without hits",
			args:   map[string]any{"action": "search", "query": "nothing"},
			routes: map[string]responder{search: reply(noHits)},
			want:   "No packages found matching 'nothing'",
		},
		{
			name:   "search options",
			args:   map[string]any{"action": "search", "query": "nginx", "type": "options"},
			routes: map[string]responder{search: reply(optionHits)},
			want:   "Found 1 options matching 'nginx':\n\n* services.nginx.enable\n  Type: boolean\n  Whether to enable Nginx.",
		},
		{
			name: "search on an unknown channel",
			args: map[string]any{"action": "search", "query": "x", "channel": "24.05"},
			err:  "Error (ERROR): Invalid channel '24.05'. Available channels: unstable, stable, beta, 26.05",
		},
		{
			name: "search on a partly matching channel",
			args: map[string]any{"action": "search", "query": "x", "channel": "26"},
			err:  "Error (ERROR): Invalid channel '26'. Available channels: 26.05",
		},
		{
			name:   "search when the backend fails",
			args:   map[string]any{"action": "search", "query": "x"},
			routes: map[string]responder{search: replyStatus(http.StatusBadGateway)},
			err:    "Error (SERVICE_ERROR): NixOS search API temporarily unavailable",
		},
		{
			name:   "info by attribute",
			args:   map[string]any{"action": "info", "query": "firefox"},
			routes: map[string]responder{search: reply(packageHits)},
			want:   "Package: firefox\nVersion: 133.0\nDescription: Web browser\nHomepage: https://firefox.com\nLicense: MPL-2.0",
		},
		{
			name:   "info by shared pname",
			args:   map[string]any{"action": "info", "query": "firefox"},
			routes: map[string]responder{search: byBody(map[string]string{`"term":{"package_attr_name"`: noHits}, pnameHits)},
			want: "Package: firefox\nAttribute: firefox-bin\nVersion: 133.0\n\n" +
				"Note: 'firefox' is a pname shared by multiple packages. Returned a representative entry (firefox-bin). " +
				"Other attributes with the same pname: firefox-esr. Pass an exact attribute to disambiguate, e.g. " +
				`{"action": "info", "query": "firefox-esr", "channel": "unstable"}.`,
		},
		{
			name:   "info for a missing package",
			args:   map[string]any{"action": "info", "query": "nope"},
			routes: map[string]responder{search: reply(noHits)},
			err:    "Error (NOT_FOUND): Package 'nope' not found",
		},
		{
			name:   "info option",
			args:   map[string]any{"action": "info", "query": "services.nginx.enable", "type": "option"},
			routes: map[string]responder{search: reply(optionHits)},
			want:   "Option: services.nginx.enable\nType: boolean\nDescription: Whether to enable Nginx.\nDefault: false\nExample: true",
		},
		{
			name: "stats",
			args: map[string]any{"action": "stats"},
			routes: map[string]responder{count: byBody(map[string]string{
				`"type":"package"`: `{"count":120000}`,
				`"type":"option"`:  `{"count":23000}`,
			}, `{"count":158988}`)},
			want: "NixOS Statistics (unstable):\n* Packages: 120,000\n* Options: 23,000",
		},
	})
}

func TestHomeManagerSource(t *testing.T) {
	search := esURL(testIndex, esSearchEndpoint)
	hmHit := `{"hits":{"total":{"value":1},"hits":[{"_source":{"option_name":"programs.git.enable","option_type":"boolean",` +
		`"option_description":"<rendered-html><p>Enable Git.</p></rendered-html>","option_default":"false"}}]}}`
	onlyHM := func(resp string) responder {
		return func(_ *http.Request, body string) (int, string) {
			if !strings.Contains(body, `"type":"home-manager-option"`) {
				return http.StatusBadRequest, ""
			}
			return http.StatusOK, resp
		}
	}
	runSourceCases(t, []sourceCase{
		{
			name:   "search",
			args:   map[string]any{"action": "search", "source": "home-manager", "query": "programs.git", "limit": 3},
			routes: map[string]responder{search: onlyHM(hmHit)},
			want:   "Found 1 Home Manager options matching 'programs.git':\n\n* programs.git.enable\n  Type: boolean\n  Enable Git.",
		},
		{
			name:   "info",
			args:   map[string]any{"action": "info", "source": "home-manager", "query": "programs.git.enable"},
			routes: map[string]responder{search: onlyHM(hmHit)},
			want:   "Option: programs.git.enable\nType: boolean\nDescription: Enable Git.\nDefault: false",
		},
		{
			name: "stats",
			args: map[string]any{"action": "stats", "source": "home-manager"},
			routes: map[string]responder{esURL(testIndex, esCountEndpoint): byBody(map[string]string{
				`"type":"home-manager-option"`: `{"count":5388}`,
			}, `{"count":158988}`)},
			want: "Home Manager Statistics (unstable):\n* Options: 5,388",
		},
	})
}

func TestDarwinSource(t *testing.T) {
	manual := map[string]responder{darwinURL: reply(string(darwinFixture(3)))}
	desc := func(n string) string {
		return "Whether to enable option " + n + " and the tool command. This also includes “man” outputs."
	}
	runSourceCases(t, []sourceCase{
		{
			name:   "search",
			args:   map[string]any{"action": "search", "source": "darwin", "query": "OPTION1"},
			routes: manual,
			want:   "Found 1 nix-darwin options matching 'OPTION1':\n\n* group1.option1.enable\n  Type: boolean\n  " + desc("1"),
		},
		{
			name:   "search without hits",
			args:   map[string]any{"action": "search", "source": "darwin", "query": "zzz"},
			routes: manual,
			want:   "No nix-darwin options found matching 'zzz'",
		},
		{
			name:   "info",
			args:   map[string]any{"action": "info", "source": "darwin", "query": "group2.option2.enable"},
			routes: manual,
			want:   "Option: group2.option2.enable\nType: boolean\nDescription: " + desc("2"),
		},
		{
			name:   "info suggests similar options",
			args:   map[string]any{"action": "info", "source": "darwin", "query": "group1"},
			routes: manual,
			err:    "Error (NOT_FOUND): Option 'group1' not found. Similar: group1.option1.enable",
		},
		{
			name:   "stats",
			args:   map[string]any{"action": "stats", "source": "darwin"},
			routes: manual,
			want:   "nix-darwin Statistics:\n* Total options: 3\n* Categories: 3\n* Top categories:\n  - group0: 1\n  - group1: 1\n  - group2: 1",
		},
		{
			name:   "browse categories",
			args:   map[string]any{"action": "browse", "source": "darwin"},
			routes: manual,
			want:   "nix-darwin categories (3 total):\n\n* group0 (1 options)\n* group1 (1 options)\n* group2 (1 options)",
		},
		{
			name:   "browse prefix",
			args:   map[string]any{"action": "browse", "source": "darwin", "query": "group2"},
			routes: manual,
			want:   "nix-darwin options with prefix 'group2' (1 found):\n\n* group2.option2.enable\n  " + desc("2"),
		},
		{
			name:   "manual unreachable",
			args:   map[string]any{"action": "search", "source": "darwin", "query": "x"},
			routes: map[string]responder{darwinURL: replyStatus(http.StatusNotFound)},
			err:    "Error (API_ERROR): nix-darwin manual API error: HTTP 404",
		},
	})
}

func TestFlakesSource(t *testing.T) {
	index := flakeIndexName(50)
	routes := map[string]responder{
		esURL(index, esCountEndpoint): reply(`{"count":10}`),
		esURL(index, esSearchEndpoint): reply(`{"hits":{"total":{"value":7},"hits":[
			{"_source":{"flake_description":"Home Manager","package_pname":"home-manager","package_attr_name":"packages.x86_64-linux.home-manager","flake_resolved":{"owner":"nix-community","repo":"home-manager"}}},
			{"_source":{"package_pname":"home-manager","package_attr_name":"packages.x86_64-linux.docs-html","flake_resolved":{"owner":"nix-community","repo":"home-manager"}}},
			{"_source":{"flake_name":"devshell","package_pname":"devshell","package_attr_name":"packages.x86_64-linux.default","flake_resolved":{"url":"https://github.com/numtide/devshell.git"}}},
			{"_source":{"package_pname":"","flake_name":""}}]}}`),
	}
	runSourceCases(t, []sourceCase{
		{
			name:   "search",
			args:   map[string]any{"action": "search", "source": "flakes", "query": "home"},
			routes: routes,
			want: "Found 7 matches (2 unique flakes) for 'home':\n\n" +
				"* home-manager\n  Repository: nix-community/home-manager\n  Home Manager\n" +
				"  Packages: packages.x86_64-linux.docs-html, packages.x86_64-linux.home-manager\n\n" +
				"* devshell\n  URL: https://github.com/numtide/devshell.git\n  Packages: packages.x86_64-linux.default",
		},
		{
			name:   "search through the nixos source",
			args:   map[string]any{"action": "search", "query": "home", "type": "flakes"},
			routes: routes,
			want: "Found 7 matches (2 unique flakes) for 'home':\n\n" +
				"* home-manager\n  Repository: nix-community/home-manager\n  Home Manager\n" +
				"  Packages: packages.x86_64-linux.docs-html, packages.x86_64-linux.home-manager\n\n" +
				"* devshell\n  URL: https://github.com/numtide/devshell.git\n  Packages: packages.x86_64-linux.default",
		},
		{
			name:   "stats",
			args:   map[string]any{"action": "stats", "source": "flakes"},
			routes: routes,
			want:   "NixOS Flakes Statistics:\n* Available packages: 10",
		},
		{
			name: "no flake index",
			args: map[string]any{"action": "stats", "source": "flakes"},
			err:  "Error (ERROR): Flake indices not found: no flake index found",
		},
	})
}

func TestFlakeHubSource(t *testing.T) {
	version := flakehubAPI + "/version/NixOS/nixpkgs/*"
	runSourceCases(t, []sourceCase{
		{
			name: "search",
			args: map[string]any{"action": "search", "source": "flakehub", "query": "nixpkgs"},
			routes: map[string]responder{flakehubAPI + "/search": reply(
				`[{"org":"NixOS","project":"nixpkgs","description":"Nix  Packages\n collection","labels":["nix","nixpkgs"]}]`)},
			want: "Found 1 flakes on FlakeHub matching 'nixpkgs':\n\n* NixOS/nixpkgs\n  Nix Packages collection\n  Labels: nix, nixpkgs\n  https://flakehub.com/flake/NixOS/nixpkgs",
		},
		{
			name:   "search outage",
			args:   map[string]any{"action": "search", "source": "flakehub", "query": "nixpkgs"},
			routes: map[string]responder{flakehubAPI + "/search": replyStatus(http.StatusServiceUnavailable)},
			err:    "Error (SERVICE_ERROR): FlakeHub API temporarily unavailable",
		},
		{
			name: "info",
			args: map[string]any{"action": "info", "source": "flakehub", "query": "NixOS/nixpkgs"},
			routes: map[string]responder{version: reply(`{"description":"Nixpkgs","simplified_version":"0.1.0","revision":"abc",
				"commit_count":123456,"visibility":"public","published_at":"2026-01-02T03:04:05Z","mirrored":true,"download_url":"https://x/y.tar.gz"}`)},
			want: "FlakeHub Flake: NixOS/nixpkgs\nDescription: Nixpkgs\nLatest Version: 0.1.0\nRevision: abc\nCommits: 123,456\n" +
				"Visibility: public\nPublished: 2026-01-02 03:04 UTC\nSource: Mirrored from GitHub\nDownload: https://x/y.tar.gz\n" +
				"FlakeHub URL: https://flakehub.com/flake/NixOS/nixpkgs",
		},
		{
			name:   "info for a missing flake",
			args:   map[string]any{"action": "info", "source": "flakehub", "query": "NixOS/nixpkgs"},
			routes: map[string]responder{version: replyStatus(http.StatusNotFound)},
			err:    "Error (NOT_FOUND): Flake 'NixOS/nixpkgs' not found on FlakeHub",
		},
		{
			name: "info without an org",
			args: map[string]any{"action": "info", "source": "flakehub", "query": "nixpkgs"},
			err:  "Error (ERROR): FlakeHub flake name must be in 'org/project' format (e.g., 'NixOS/nixpkgs')",
		},
		{
			name: "stats",
			args: map[string]any{"action": "stats", "source": "flakehub"},
			routes: map[string]responder{flakehubAPI + "/flakes": reply(
				`[{"org":"NixOS","labels":["nix"]},{"org":"NixOS","labels":["nix","x"]},{"org":"","labels":[]}]`)},
			want: "FlakeHub Statistics:\n* Total flakes: 3\n* Organizations: 2\n* Top organizations:\n  - NixOS: 2 flakes\n  - unknown: 1 flakes\n" +
				"* Top labels:\n  - nix: 2 flakes\n  - x: 1 flakes\n\nFlakeHub URL: https://flakehub.com/",
		},
	})
}

func TestWikiSource(t *testing.T) {
	runSourceCases(t, []sourceCase{
		{
			name: "search",
			args: map[string]any{"action": "search", "source": "wiki", "query": "home-manager"},
			routes: map[string]responder{wikiAPI: func(req *http.Request, _ string) (int, string) {
				if req.URL.Query().Get("srsearch") != "home manager" || req.URL.Query().Get("srlimit") != "20" {
					return http.StatusBadRequest, ""
				}
				return http.StatusOK, `{"query":{"search":[{"title":"Home Manager","snippet":"Use <span class=\"searchmatch\">home</span> manager","wordcount":1234}]}}`
			}},
			want: "Found 1 wiki articles matching 'home-manager':\n\n* Home Manager\n  https://wiki.nixos.org/wiki/Home_Manager\n  Use home manager\n  (1,234 words)",
		},
		{
			name:   "info",
			args:   map[string]any{"action": "info", "source": "wiki", "query": "Flakes"},
			routes: map[string]responder{wikiAPI: reply(`{"query":{"pages":{"123":{"title":"Flakes","extract":"Flakes are..."}}}}`)},
			want:   "Wiki: Flakes\nURL: https://wiki.nixos.org/wiki/Flakes\n\nFlakes are...",
		},
		{
			name:   "info for a missing page",
			args:   map[string]any{"action": "info", "source": "wiki", "query": "Nope"},
			routes: map[string]responder{wikiAPI: reply(`{"query":{"pages":{"-1":{"title":"Nope","missing":""}}}}`)},
			err:    "Error (NOT_FOUND): Wiki page 'Nope' not found",
		},
	})
}

const nixdevIndexFixture = `
Search.setIndex({"docnames":["tutorials/flakes","guides/recipes/python"],"titles":["Flakes tutorial","Python recipes"],
"terms":{"flake":0,"flakes":[0],"python":[1],"packag":[0,1]},"envversion":{"sphinx":64}})`

func TestNixdevSource(t *testing.T) {
	index := map[string]responder{nixdevIndexURL: reply(nixdevIndexFixture)}
	runSourceCases(t, []sourceCase{
		{
			name:   "search",
			args:   map[string]any{"action": "search", "source": "nix-dev", "query": "flake"},
			routes: index,
			want:   "Found 1 nix.dev docs matching 'flake':\n\n* Flakes tutorial\n  https://nix.dev/tutorials/flakes",
		},
		{
			name:   "search ranks by term hits",
			args:   map[string]any{"action": "search", "source": "nix-dev", "query": "packag python"},
			routes: index,
			want:   "Found 2 nix.dev docs matching 'packag python':\n\n* Python recipes\n  https://nix.dev/guides/recipes/python\n\n* Flakes tutorial\n  https://nix.dev/tutorials/flakes",
		},
		{
			name:   "search with a malformed index",
			args:   map[string]any{"action": "search", "source": "nix-dev", "query": "flake"},
			routes: map[string]responder{nixdevIndexURL: reply(`{"docnames":[]}`)},
			err:    "Error (API_ERROR): nix.dev API error: parsing the nix.dev search index: unexpected format",
		},
		{
			name:   "info",
			args:   map[string]any{"action": "info", "source": "nix-dev", "query": "https://nix.dev/tutorials/flakes.html#x"},
			routes: map[string]responder{nixdevBaseURL + "/_sources/tutorials/flakes.md": reply("# Flakes tutorial\n\nBody text.\n")},
			want:   "Title: Flakes tutorial\nSource: https://nix.dev/tutorials/flakes.html\nDocname: tutorials/flakes\n\n# Flakes tutorial\n\nBody text.",
		},
		{
			name:   "info truncates large pages",
			args:   map[string]any{"action": "info", "source": "nix-dev", "query": "big"},
			routes: map[string]responder{nixdevBaseURL + "/_sources/big.md": reply(strings.Repeat("x", nixdevMaxMDBytes+10))},
			want:   "Title: big\nSource: https://nix.dev/big.html\nDocname: big\n\n" + strings.Repeat("x", nixdevMaxMDBytes) + "\n\n[truncated]",
		},
		{
			name:   "info for a missing page",
			args:   map[string]any{"action": "info", "source": "nix-dev", "query": "tutorials/missing"},
			routes: map[string]responder{nixdevBaseURL + "/_sources/tutorials/missing.md": replyStatus(http.StatusNotFound)},
			err:    "Error (NOT_FOUND): nix.dev page not found: tutorials/missing",
		},
		{
			name: "info rejects traversal",
			args: map[string]any{"action": "info", "source": "nix-dev", "query": "../etc/passwd"},
			err:  "Error (ERROR): Invalid docname: path traversal not allowed",
		},
	})
}

const noogleData = `{"builtinTypes":{"int":{}},"data":[
{"meta":{"title":"lib.lists.map","path":["lib","lists","map"],"aliases":[["builtins","map"],["lib","map"]],"signature":"map :: (a -> b) -> [a] -> [b]\n",
 "primop_meta":null,"lambda_position":{"file":"/nix/store/x-source/lib/lists.nix","line":10,"column":3},"attr_position":null},
 "content":{"content":"Apply <b>f</b> to each element","source":null}},
{"meta":{"title":"builtins.map","path":["builtins","map"],"aliases":[],"signature":null,"primop_meta":{"name":"map","args":["f","list"],"arity":2}},
 "content":{"content":"Apply the function","source":null}},
{"meta":{"title":"lib.strings.concatMapStrings","path":["lib","strings","concatMapStrings"],"aliases":null,"signature":null},"content":null}
],"upstreamInfo":{"rev":"x"}}`

func TestNoogleSource(t *testing.T) {
	data := map[string]responder{noogleAPI: reply(noogleData)}
	mapDoc := "Noogle Function: lib.lists.map\nType: map :: (a -> b) -> [a] -> [b]\nPath: lib.lists.map\nAliases: builtins.map, lib.map\n\n" +
		"Description:\nApply f to each element\n\nSource: /nix/store/x-source/lib/lists.nix:10"
	runSourceCases(t, []sourceCase{
		{
			name:   "search",
			args:   map[string]any{"action": "search", "source": "noogle", "query": "MAP"},
			routes: data,
			want: "Found 3 Noogle functions matching 'MAP':\n\n* builtins.map\n  Apply the function\n\n" +
				"* lib.lists.map\n  Type: map :: (a -> b) -> [a] -> [b]\n  Apply f to each element\n  Aliases: builtins.map, lib.map\n\n" +
				"* lib.strings.concatMapStrings",
		},
		{
			name:   "info by alias",
			args:   map[string]any{"action": "info", "source": "noogle", "query": "lib.map"},
			routes: data,
			want:   mapDoc,
		},
		{
			name:   "info prefers the exact path over an alias",
			args:   map[string]any{"action": "info", "source": "noogle", "query": "builtins.map"},
			routes: data,
			want:   "Noogle Function: builtins.map\nPath: builtins.map\nPrimop: Yes (arity: 2, args: f, list)\n\nDescription:\nApply the function",
		},
		{
			name:   "info suggests similar functions",
			args:   map[string]any{"action": "info", "source": "noogle", "query": "concat"},
			routes: data,
			err:    "Error (NOT_FOUND): Function 'concat' not found. Similar: lib.strings.concatMapStrings",
		},
		{
			name:   "info for an unknown function",
			args:   map[string]any{"action": "info", "source": "noogle", "query": "zzz"},
			routes: data,
			err:    "Error (NOT_FOUND): Noogle function 'zzz' not found",
		},
		{
			name:   "stats",
			args:   map[string]any{"action": "stats", "source": "noogle"},
			routes: data,
			want: "Noogle Statistics:\n* Total functions: 3\n* With type signatures: 1\n* With documentation: 2\n* Categories: 3\n" +
				"* Top categories:\n  - builtins.map: 1\n  - lib.lists: 1\n  - lib.strings: 1\n\nData source: noogle.dev (updated daily)",
		},
		{
			name:   "browse categories",
			args:   map[string]any{"action": "browse", "source": "noogle"},
			routes: data,
			want:   "Noogle function categories (3 total):\n\n* builtins.map (1 functions)\n* lib.lists (1 functions)\n* lib.strings (1 functions)",
		},
		{
			name:   "browse prefix",
			args:   map[string]any{"action": "browse", "source": "noogle", "query": "lib."},
			routes: data,
			want: "Noogle functions with prefix 'lib.' (2 found):\n\n* lib.lists.map\n  Type: map :: (a -> b) -> [a] -> [b]\n  Apply f to each element\n\n" +
				"* lib.strings.concatMapStrings",
		},
		{
			name:   "data without functions",
			args:   map[string]any{"action": "stats", "source": "noogle"},
			routes: map[string]responder{noogleAPI: reply(`{"builtinTypes":{}}`)},
			err:    "Error (API_ERROR): Noogle API error: reading the Noogle data: no data array",
		},
	})
}

const (
	helloPkg = `[{"name":"hello","version":"2.12.3","summary":"Program that produces a familiar, friendly greeting","description":"GNU Hello prints.",
	"license":"GPL-3.0-or-later","homepage":"https://www.gnu.org/software/hello/manual/","platforms":["x86_64-linux","aarch64-darwin"],
	"commit_hash":"55ba7f49ef2962b42cbd126522b7df5f95037679","last_updated":1790981744,
	"systems":{"x86_64-linux":{"attr_paths":["hello"],"programs":["hello"]},"aarch64-darwin":{"attr_paths":["hello"],"programs":["hello"]}}},
	{"version":"2.12.1","platforms":[{"system":"x86_64-linux"}],"commit_hash":"nothex","last_updated":"2025-01-01T00:00:00Z"}]`
	helloResolve = `{"name":"hello","version":"2.12.3","systems":{
	"x86_64-linux":{"flake_installable":{"ref":{"type":"github","owner":"NixOS","repo":"nixpkgs","rev":"55ba7f49ef2962b42cbd126522b7df5f95037679"},"attr_path":"hello"},
	  "outputs":[{"name":"dev","path":"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-hello-dev"},{"name":"out","path":"/nix/store/0xy6jlccm8kfpwmhkxabz3638lchyi74-hello-2.12.3","default":true}]},
	"aarch64-darwin":{"flake_installable":{"ref":{"type":"github","owner":"NixOS","repo":"nixpkgs","rev":"3d46470bb3030020f7e1361f33514854f5bfa86d"},"attr_path":"hello"},
	  "outputs":[{"name":"out","path":"/nix/store/mklmiipy424axj6zgl1vnqg6a58mdz77-hello-2.12.3"}]}}}`
	linuxHello  = "/nix/store/0xy6jlccm8kfpwmhkxabz3638lchyi74-hello-2.12.3"
	darwinHello = "/nix/store/mklmiipy424axj6zgl1vnqg6a58mdz77-hello-2.12.3"
)

func nixhubRoutes() map[string]responder {
	return map[string]responder{
		nixhubAPI + "/v1/pkg": func(req *http.Request, _ string) (int, string) {
			if req.URL.Query().Get("name") != "hello" {
				return http.StatusNotFound, ""
			}
			return http.StatusOK, helloPkg
		},
		nixhubAPI + "/v2/resolve": func(req *http.Request, _ string) (int, string) {
			if req.URL.Query().Get("name") != "hello" {
				return http.StatusBadRequest, ""
			}
			return http.StatusOK, helloResolve
		},
		cacheNixosOrg + "/0xy6jlccm8kfpwmhkxabz3638lchyi74.narinfo": reply("StorePath: " + linuxHello + "\nCompression: xz\nFileSize: 12345\nNarSize: 67890\n"),
		cacheNixosOrg + "/mklmiipy424axj6zgl1vnqg6a58mdz77.narinfo": replyStatus(http.StatusNotFound),
	}
}

func TestNixHubSource(t *testing.T) {
	linuxCached := "System: x86_64-linux\n  Store path: " + linuxHello + "\n  Status: CACHED\n  Download size: " + ui.Bytes(12345) +
		"\n  Unpacked size: " + ui.Bytes(67890) + "\n  Compression: xz"
	runSourceCases(t, []sourceCase{
		{
			name: "search",
			args: map[string]any{"action": "search", "source": "nixhub", "query": "hello"},
			routes: map[string]responder{nixhubAPI + "/v2/search": reply(`{"total_results":29,"results":[
				{"name":"hello","summary":"Greeting","last_updated":"2026-10-02T22:55:44Z"},{"name":"hello-go","description":"Go hello","version":"1.0"}]}`)},
			want: "Found 2 of 29 packages on NixHub matching 'hello':\n\n* hello\n  Greeting\n  Updated: 2026-10-02\n\n* hello-go\n  Version: 1.0\n  Go hello",
		},
		{
			name:   "info",
			args:   map[string]any{"action": "info", "source": "nixhub", "query": "hello"},
			routes: nixhubRoutes(),
			want: "Package: hello\nVersion: 2.12.3\nSummary: Program that produces a familiar, friendly greeting\nDescription: GNU Hello prints.\n\n" +
				"License: GPL-3.0-or-later\nHomepage: https://www.gnu.org/software/hello/manual/\nPrograms: hello\nPlatforms: aarch64-darwin, x86_64-linux\n\n" +
				"Flake Reference:\n  github:NixOS/nixpkgs/3d46470b#hello\n\nStore Paths:\n  aarch64-darwin: " + darwinHello + "\n  x86_64-linux: " + linuxHello,
		},
		{
			name:   "info for a missing package",
			args:   map[string]any{"action": "info", "source": "nixhub", "query": "nope"},
			routes: nixhubRoutes(),
			err:    "Error (NOT_FOUND): Package 'nope' not found",
		},
		{
			name:   "cache",
			args:   map[string]any{"action": "cache", "query": "hello"},
			routes: nixhubRoutes(),
			want: "Binary Cache Status: hello@2.12.3\n\nSystem: aarch64-darwin\n  Store path: " + darwinHello + "\n  Status: NOT CACHED\n\n" +
				linuxCached,
		},
		{
			name:   "cache for one system",
			args:   map[string]any{"action": "cache", "query": "hello", "system": "x86_64-linux"},
			routes: nixhubRoutes(),
			want:   "Binary Cache Status: hello@2.12.3\n\n" + linuxCached,
		},
		{
			name:   "cache for an unknown system",
			args:   map[string]any{"action": "cache", "query": "hello", "system": "riscv64-linux"},
			routes: nixhubRoutes(),
			err:    "Error (NOT_FOUND): System 'riscv64-linux' not available. Available: aarch64-darwin, x86_64-linux",
		},
		{
			name:   "cache for a missing package",
			args:   map[string]any{"action": "cache", "query": "nope"},
			routes: nixhubRoutes(),
			err:    "Error (NOT_FOUND): Package 'nope' not found",
		},
	})
}

func TestNixvimIsUnavailable(t *testing.T) {
	s, _, _ := newTestServer(t)
	for _, act := range []string{"search", "info", "stats", "browse"} {
		_, err := callNix(t, s, map[string]any{"action": act, "source": "nixvim", "query": "x"})
		if te := asToolError(err); te.code != codeUnavailable {
			t.Errorf("%s: error = %v, want %s", act, err, codeUnavailable)
		}
	}
}

func TestVersions(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
		want string
		err  string
	}{
		{
			name: "history",
			args: `{"package":"hello"}`,
			want: "Package: hello\nLicense: GPL-3.0-or-later\nHomepage: https://www.gnu.org/software/hello/manual/\nPrograms: hello\nTotal versions: 2\n\n" +
				"Recent versions (2 of 2):\n\n* 2.12.3\n  Updated: 2026-10-02\n  Platforms: Linux and macOS\n" +
				"  Nixpkgs commit: 55ba7f49ef2962b42cbd126522b7df5f95037679\n  Attribute: hello\n\n* 2.12.1\n  Updated: 2025-01-01\n  Platforms: Linux",
		},
		{
			name: "history limited",
			args: `{"package":"hello","limit":1}`,
			want: "Package: hello\nLicense: GPL-3.0-or-later\nHomepage: https://www.gnu.org/software/hello/manual/\nPrograms: hello\nTotal versions: 2\n\n" +
				"Recent versions (1 of 2):\n\n* 2.12.3\n  Updated: 2026-10-02\n  Platforms: Linux and macOS\n" +
				"  Nixpkgs commit: 55ba7f49ef2962b42cbd126522b7df5f95037679\n  Attribute: hello",
		},
		{
			name: "one version",
			args: `{"package":"hello","version":"2.12.3"}`,
			want: "Found hello version 2.12.3\n\nNixpkgs commit: 55ba7f49ef2962b42cbd126522b7df5f95037679\n  Attribute: hello",
		},
		{
			name: "unknown version",
			args: `{"package":"hello","version":"9"}`,
			want: "Version 9 not found for hello\nAvailable: 2.12.3, 2.12.1",
		},
		{
			name: "unknown package",
			args: `{"package":"nope"}`,
			err:  "Error (NOT_FOUND): Package 'nope' not found",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newTestServer(t, nixhubRoutes())
			got, err := s.call(t.Context(), parseVersions, []byte(tc.args), staticRoots{})
			if errText(err) != tc.err {
				t.Fatalf("error = %q, want %q", errText(err), tc.err)
			}
			if got != tc.want {
				t.Fatalf("output:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestChannels(t *testing.T) {
	const note = "Note: 'stable' always points to current stable release."
	for _, tc := range []struct {
		name   string
		routes map[string]responder
		want   string
	}{
		{
			name:   "discovered",
			routes: channelRoutes(),
			want: "NixOS Channels:\n\n" +
				"* 26.05 -> latest-48-nixos-26.05\n  Status: Available (155,783 documents)\n  Branch: nixos-26.05\n" +
				"  Branch HEAD: " + releaseHead + " (upstream; may be ahead of indexed data)\n\n" +
				"* beta -> latest-48-nixos-26.05\n  Status: Available (155,783 documents)\n  Branch: nixos-26.05\n" +
				"  Branch HEAD: " + releaseHead + " (upstream; may be ahead of indexed data)\n\n" +
				"* stable (current: 26.05) -> latest-48-nixos-26.05\n  Status: Available (155,783 documents)\n  Branch: nixos-26.05\n" +
				"  Branch HEAD: " + releaseHead + " (upstream; may be ahead of indexed data)\n\n" +
				"* unstable -> latest-48-nixos-unstable\n  Status: Available (158,988 documents)\n  Branch: nixos-unstable\n" +
				"  Branch HEAD: " + unstableHead + " (upstream; may be ahead of indexed data)\n\n" + note,
		},
		{
			name:   "fallback",
			routes: map[string]responder{esAliasesURL: replyStatus(http.StatusInternalServerError)},
			want: "WARNING: Using fallback channels (API discovery failed)\n\nNixOS Channels:\n\n" +
				"* 25.11 -> latest-48-nixos-25.11\n  Status: Unavailable (Unknown)\n  Branch: nixos-25.11\n\n" +
				"* 26.05 -> latest-48-nixos-26.05\n  Status: Unavailable (Unknown)\n  Branch: nixos-26.05\n\n" +
				"* beta -> latest-48-nixos-26.05\n  Status: Unavailable (Unknown)\n  Branch: nixos-26.05\n\n" +
				"* stable (current: 26.05) -> latest-48-nixos-26.05\n  Status: Unavailable (Unknown)\n  Branch: nixos-26.05\n\n" +
				"* unstable -> latest-48-nixos-unstable\n  Status: Unavailable (Unknown)\n  Branch: nixos-unstable\n\n" + note,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := newTestServer(t, tc.routes)
			got, err := callNix(t, s, map[string]any{"action": "channels"})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got, tc.want) {
				t.Fatalf("output:\n%s\nwant prefix:\n%s", got, tc.want)
			}
		})
	}
}

func TestRequestsCarryTheirHeaders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   map[string]any
		url    string
		header string
		want   string
	}{
		{"FlakeHub asks for JSON", map[string]any{"action": "search", "source": "flakehub", "query": "x"}, flakehubAPI + "/search", headerAccept, mimeJSON},
		{"search.nixos.org authenticates", map[string]any{"action": "search", "query": "x"}, esURL(testIndex, esSearchEndpoint), headerAuthorization, esHeader.Get(headerAuthorization)},
		{"search.nixos.org gets JSON", map[string]any{"action": "search", "query": "x"}, esURL(testIndex, esSearchEndpoint), headerContentType, mimeJSON},
		{"every request names the client", map[string]any{"action": "search", "source": "wiki", "query": "x"}, wikiAPI, headerUserAgent, userAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			s, _, _ := newTestServer(t, channelRoutes(), map[string]responder{tc.url: func(req *http.Request, _ string) (int, string) {
				got = req.Header.Get(tc.header)
				return http.StatusServiceUnavailable, ""
			}})
			if _, err := callNix(t, s, tc.args); err == nil {
				t.Fatal("expected the 503 to surface")
			}
			if got != tc.want {
				t.Fatalf("%s = %q, want %q", tc.header, got, tc.want)
			}
		})
	}
}
