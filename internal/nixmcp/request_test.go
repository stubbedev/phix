package nixmcp

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseNix(t *testing.T) {
	for _, tc := range []struct {
		args string
		want command
		err  string
	}{
		{args: ``, err: `Error (ERROR): Unknown action: "". Must be one of: search, info, stats, browse, channels, flake-inputs, cache, store. Example: {"action": "search", "query": "firefox"}`},
		{args: `not json`, err: "Error (ERROR): invalid arguments: invalid character 'o' in literal null (expecting 'u')"},
		{args: `{"action":"search","query":"firefox"}`, want: searchCmd{source: sourceNixOS, kind: searchPackages, query: "firefox", limit: 20, channel: "unstable"}},
		{args: `{"action":"search","query":"nginx","type":"options","limit":"5","channel":"25.11"}`, want: searchCmd{source: sourceNixOS, kind: searchOptions, query: "nginx", limit: 5, channel: "25.11"}},
		{args: `{"action":"search","query":"git","source":"wiki","type":"bogus","limit":7.0}`, want: searchCmd{source: sourceWiki, kind: searchPackages, query: "git", limit: 7, channel: "unstable"}},
		{args: `{"action":"search","query":"x","type":"bogus"}`, err: `Error (ERROR): For source=nixos, type must be one of: packages, options, programs, flakes. Example: {"action": "search", "query": "nginx", "type": "options"}`},
		{args: `{"action":"search","query":"x","source":"bogus"}`, err: `Error (ERROR): Unknown source: "bogus". Must be one of: nixos, home-manager, darwin, flakes, flakehub, nixvim, wiki, nix-dev, noogle, nixhub.`},
		{args: `{"action":"search"}`, err: `Error (ERROR): Query required for search. Example: {"action": "search", "query": "firefox"}`},
		{args: `{"action":"search","query":"x","limit":101}`, err: "Error (ERROR): Limit must be 1-100"},
		{args: `{"action":"search","query":"x","limit":0}`, err: "Error (ERROR): Limit must be 1-100"},
		{args: `{"action":"search","query":"x","limit":2.5}`, err: "Error (ERROR): invalid arguments: want an integer, got 2.5"},
		{args: `{"action":"search","query":"x","limit":true}`, err: "Error (ERROR): invalid arguments: want an integer, got true"},
		{args: `{"action":"search","query":5}`, err: "Error (ERROR): invalid arguments: json: cannot unmarshal number into Go struct field nixArgs.query of type string"},
		{args: `{"action":"info","query":"firefox","type":"options"}`, want: infoCmd{source: sourceNixOS, kind: infoOption, query: "firefox", channel: "unstable"}},
		{args: `{"action":"info","query":"firefox","type":"package"}`, want: infoCmd{source: sourceNixOS, kind: infoPackage, query: "firefox", channel: "unstable"}},
		{args: `{"action":"info","query":"x","type":"programs"}`, err: `Error (ERROR): For source=nixos, type must be one of: package, option. Example: {"action": "info", "query": "services.nginx.enable", "type": "option"}`},
		{args: `{"action":"info","query":"x","source":"flakes"}`, err: `Error (ERROR): action=info is not supported for source=flakes. Use action=search instead. Example: {"action": "search", "source": "flakes", "query": "x"}.`},
		{args: `{"action":"info","query":"x","source":"bogus"}`, err: `Error (ERROR): Unknown source: "bogus". For action=info, must be one of: nixos, home-manager, darwin, flakehub, wiki, nix-dev, noogle, nixhub.`},
		{args: `{"action":"info"}`, err: `Error (ERROR): Name required for info. Example: {"action": "info", "query": "firefox"}`},
		{args: `{"action":"stats","source":"noogle"}`, want: statsCmd{source: sourceNoogle, channel: "unstable"}},
		{args: `{"action":"stats","source":"wiki"}`, err: "Error (ERROR): Stats not available for source=wiki."},
		{args: `{"action":"stats","source":"bogus"}`, err: `Error (ERROR): Unknown source: "bogus". For action=stats, must be one of: nixos, home-manager, darwin, flakes, flakehub, noogle.`},
		{args: `{"action":"options","source":"noogle","query":"lib"}`, want: browseCmd{source: sourceNoogle, prefix: "lib"}},
		{args: `{"action":"browse","source":"darwin"}`, want: browseCmd{source: sourceDarwin}},
		{args: `{"action":"browse","source":"home-manager"}`, err: "Error (ERROR): action=browse is not available for source=home-manager via search.nixos.org. Use action=search with source=home-manager and an option-name fragment or keyword."},
		{args: `{"action":"browse"}`, err: `Error (ERROR): action=browse is not for NixOS. To search NixOS options, use: {"action": "search", "query": "nginx", "type": "options"}. To get a specific option's details, use: {"action": "info", "query": "services.nginx.enable", "type": "option"}.`},
		{args: `{"action":"browse","source":"wiki"}`, err: `Error (ERROR): action=browse only supports source in: darwin, noogle. Example: {"action": "browse", "query": "programs", "source": "darwin"}`},
		{args: `{"action":"channels"}`, want: channelsCmd{}},
		{args: `{"action":"flake-inputs"}`, want: flakeInputsCmd{op: flakeList, limit: 20}},
		{args: `{"action":"flake-inputs","source":"/srv/flake","type":"packages"}`, want: flakeInputsCmd{dir: "/srv/flake", op: flakeList, limit: 20}},
		{args: `{"action":"flake-inputs","source":"nixos","type":"ls","query":"nixpkgs:lib"}`, want: flakeInputsCmd{op: flakeLs, query: "nixpkgs:lib", limit: 20}},
		{args: `{"action":"flake-inputs","type":"read","query":"nixpkgs:flake.nix"}`, want: flakeInputsCmd{op: flakeRead, query: "nixpkgs:flake.nix", limit: 500}},
		{args: `{"action":"flake-inputs","type":"read","query":"a:b","limit":20}`, want: flakeInputsCmd{op: flakeRead, query: "a:b", limit: 20}},
		{args: `{"action":"flake-inputs","type":"read","query":"a:b","limit":2001}`, err: "Error (ERROR): Limit must be 1-2000 for flake-inputs read"},
		{args: `{"action":"flake-inputs","type":"ls"}`, err: "Error (ERROR): Query required for ls (input name or input:path)"},
		{args: `{"action":"flake-inputs","type":"read"}`, err: "Error (ERROR): Query required for read (input:path format)"},
		{args: `{"action":"flake-inputs","type":"cat"}`, err: "Error (ERROR): Type must be one of: list, ls, read for flake-inputs"},
		{args: `{"action":"cache","query":"hello"}`, want: cacheCmd{pkg: "hello", version: "latest"}},
		{args: `{"action":"cache","query":"hello","version":"2.12","system":"x86_64-linux"}`, want: cacheCmd{pkg: "hello", version: "2.12", system: "x86_64-linux"}},
		{args: `{"action":"cache"}`, err: "Error (ERROR): Package name required for cache action"},
		{args: `{"action":"store","type":"ls","query":"/nix/store/x"}`, want: storeCmd{op: storeLs, path: "/nix/store/x", limit: 500}},
		{args: `{"action":"store","type":"read","query":"/nix/store/x","limit":2000}`, want: storeCmd{op: storeRead, path: "/nix/store/x", limit: 2000}},
		{args: `{"action":"store","query":"/nix/store/x"}`, err: `Error (ERROR): Type must be one of: ls, read for store. Example: {"action": "store", "type": "ls", "query": "/nix/store/<hash>-<name>"}`},
		{args: `{"action":"store","type":"read"}`, err: `Error (ERROR): Query required for store (absolute /nix/store/ path). Example: {"action": "store", "type": "ls", "query": "/nix/store/<hash>-<name>"}`},
		{args: `{"action":"store","type":"read","query":"/nix/store/x","limit":2001}`, err: "Error (ERROR): Limit must be 1-2000 for store read"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			got, err := parseNix(json.RawMessage(tc.args))
			if errText(err) != tc.err {
				t.Fatalf("error = %q, want %q", errText(err), tc.err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("command = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestParseVersions(t *testing.T) {
	for _, tc := range []struct {
		args string
		want command
		err  string
	}{
		{args: `{"package":" hello "}`, want: versionsCmd{pkg: "hello", limit: 10}},
		{args: `{"package":"python3Packages.requests","version":"2.32.3","limit":50}`, want: versionsCmd{pkg: "python3Packages.requests", version: "2.32.3", limit: 50}},
		{args: `{}`, err: "Error (ERROR): Package name required"},
		{args: `{"package":"bad name!"}`, err: "Error (ERROR): Invalid package name"},
		{args: `{"package":"hello","limit":51}`, err: "Error (ERROR): Limit must be 1-50"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			got, err := parseVersions(json.RawMessage(tc.args))
			if errText(err) != tc.err {
				t.Fatalf("error = %q, want %q", errText(err), tc.err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("command = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func jsonTags(v any) []string {
	rt := reflect.TypeOf(v)
	tags := make([]string, 0, rt.NumField())
	for f := range rt.Fields() {
		tags = append(tags, f.Tag.Get("json"))
	}
	slices.Sort(tags)
	return tags
}

func schemaKeys(s objectSchema) []string {
	keys := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestSchemasDescribeTheDecodedArguments(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema objectSchema
		args   any
	}{
		{nixToolName, nixSchema(), nixArgs{}},
		{versionsToolName, versionsSchema(), versionsArgs{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, want := schemaKeys(tc.schema), jsonTags(tc.args); !slices.Equal(got, want) {
				t.Fatalf("schema properties %v, decoded fields %v", got, want)
			}
			for _, req := range tc.schema.Required {
				if _, ok := tc.schema.Properties[req]; !ok {
					t.Fatalf("required %q is not a property", req)
				}
			}
		})
	}
}

func TestNixSchemaListsEveryAcceptedValue(t *testing.T) {
	props := nixSchema().Properties
	for _, a := range actionNames {
		if _, err := parseNix(json.RawMessage(`{"action":"` + a + `"}`)); err != nil && strings.Contains(err.Error(), "Unknown action") {
			t.Fatalf("listed action %q is rejected", a)
		}
	}
	if !slices.Equal(props[argAction].Enum, append(slices.Clone(actionNames), browseAlias)) {
		t.Fatalf("action enum = %v", props[argAction].Enum)
	}
	for _, src := range sourceNames {
		if !strings.Contains(props[argSource].Description, src) {
			t.Fatalf("source description misses %q", src)
		}
	}
	for _, names := range [][]string{searchKindNames, infoKindNames, flakeOpNames, storeOpNames} {
		if !strings.Contains(props[argType].Description, strings.Join(names, ", ")) {
			t.Fatalf("type description misses %v", names)
		}
	}
	if got := props[argLimit].Description; got != "Max results. 1-100 (or 1-2000 for flake-inputs read and store, default 500)." {
		t.Fatalf("limit description = %q", got)
	}
}

func TestIntArg(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want intArg
		err  bool
	}{
		{in: `null`, want: intArg{}},
		{in: `12`, want: intArg{value: 12, set: true}},
		{in: `"12"`, want: intArg{value: 12, set: true}},
		{in: `" 7 "`, want: intArg{value: 7, set: true}},
		{in: `3.0`, want: intArg{value: 3, set: true}},
		{in: `-4`, want: intArg{value: -4, set: true}},
		{in: `3.5`, err: true},
		{in: `"x"`, err: true},
		{in: `[]`, err: true},
		{in: `1e12`, err: true},
	} {
		var got intArg
		err := got.UnmarshalJSON([]byte(tc.in))
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("UnmarshalJSON(%s) = %+v, %v; want %+v, err=%v", tc.in, got, err, tc.want, tc.err)
		}
	}
}
