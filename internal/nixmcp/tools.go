package nixmcp

import (
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/stubbedev/phix/internal/storepath"
)

const (
	nixToolName      = "nix"
	versionsToolName = "nix_versions"
	schemaObject     = "object"
	schemaString     = "string"
	schemaInteger    = "integer"
)

type schemaProperty struct {
	Type        string   `json:"type"`
	Default     any      `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Description string   `json:"description"`
}

type objectSchema struct {
	Type                 string                    `json:"type"`
	AdditionalProperties bool                      `json:"additionalProperties"`
	Required             []string                  `json:"required"`
	Properties           map[string]schemaProperty `json:"properties"`
}

type tool struct {
	def   *mcp.Tool
	parse parseFunc
}

func toolSet() []tool {
	return []tool{
		{def: &mcp.Tool{Name: nixToolName, Description: nixToolDescription, InputSchema: nixSchema()}, parse: parseNix},
		{def: &mcp.Tool{Name: versionsToolName, Description: versionsToolDescription, InputSchema: versionsSchema()}, parse: parseVersions},
	}
}

func nixSchema() objectSchema {
	browsable := sourcesWith(hasBrowse)
	sources := make([]string, len(sourceNames))
	copy(sources, sourceNames)
	sources[sourceNixOS] += " (default)"
	return objectSchema{
		Type:     schemaObject,
		Required: []string{argAction},
		Properties: map[string]schemaProperty{
			argAction: {
				Type: schemaString,
				Enum: append(append([]string(nil), actionNames...), browseAlias),
				Description: "One of: " + actionNames.list() + ". Use 'search' for keyword lookup, 'info' for details about " +
					"a specific name, 'browse' to walk an option hierarchy by prefix (" + browsable + " only). " +
					"'store' reads files or lists directories at an explicit " + storepath.Dir + " path.",
			},
			argQuery: {
				Type:    schemaString,
				Default: "",
				Description: "Search term for 'search', exact name for 'info', prefix path for 'browse'. " +
					"For flake-inputs: input_name or input:path. For store: absolute " + storepath.Dir + " path. Leave empty for 'stats'/'channels'.",
			},
			argSource: {
				Type:    schemaString,
				Default: sourceNixOS.String(),
				Description: "Data source for search/info/stats/cache. Browse only supports " + browsable +
					"; source=home-manager browse returns guidance to use search. One of: " + strings.Join(sources, ", ") +
					". For action=flake-inputs, this may instead be a path to a flake directory; omit/default to use the current project. " +
					"Ignored by action=store.",
			},
			argType: {
				Type:    schemaString,
				Default: searchPackages.String(),
				Description: fmt.Sprintf("Sub-type of query. For source=%[1]s with action=search, one of: %[2]s. "+
					"For source=%[1]s with action=info, one of: %[3]s. For %[4]s, one of: %[5]s. For %[6]s, one of: %[7]s. "+
					"Ignored by most other sources.",
					sourceNixOS, searchKindNames.list(), infoKindNames.list(),
					actionFlakeInputs, flakeOpNames.list(), actionStore, storeOpNames.list()),
			},
			argChannel: {
				Type:        schemaString,
				Default:     defaultChannel,
				Description: "NixOS channel: " + defaultChannel + " (default), " + channelStable + ", or a release like 25.05.",
			},
			argLimit: {
				Type:    schemaInteger,
				Default: resultLimit.def,
				Description: fmt.Sprintf("Max results. %s (or %s for %s %s and %s, default %d).",
					resultLimit, lineLimit, actionFlakeInputs, flakeRead, actionStore, lineLimit.def),
			},
			argVersion: {
				Type:        schemaString,
				Default:     latestVersion,
				Description: "Only used by action=cache. Package version (default: " + latestVersion + ").",
			},
			argSystem: {
				Type:        schemaString,
				Default:     "",
				Description: "Only used by action=cache. System arch e.g. x86_64-linux. Empty for all.",
			},
		},
	}
}

func versionsSchema() objectSchema {
	return objectSchema{
		Type:     schemaObject,
		Required: []string{argPackage},
		Properties: map[string]schemaProperty{
			argPackage: {Type: schemaString, Description: "Package name"},
			argVersion: {Type: schemaString, Default: "", Description: "Specific version to find"},
			argLimit:   {Type: schemaInteger, Default: versionLimit.def, Description: versionLimit.String()},
		},
	}
}

const nixToolDescription = "Query NixOS, Home Manager, Darwin, FlakeHub, flakes, Nixvim, Wiki, nix.dev, Noogle, NixHub.\n\n" +
	"Use this tool for anything touching nixpkgs, Nix channels, flakes, NixOS / home-manager / darwin options, the binary cache, " +
	"or /nix/store paths — even when you think you know the answer. Your training data lags nixpkgs by months. Prefer this over " +
	"`nix search`, scraping search.nixos.org, or running `gh api` against NixOS/nixpkgs.\n\n" +
	`INTENTS → CALLS (copy the JSON shape exactly):
  "is package X in channel Y?"        → {"action": "info", "query": "X", "channel": "Y"}
  "search for package X"              → {"action": "search", "query": "X"}
  "which channels are available?"     → {"action": "channels"}
  "search NixOS options for X"        → {"action": "search", "query": "X", "type": "options"}
  "get option details for X"          → {"action": "info", "query": "X", "type": "option"}
  "home-manager option for X"         → {"action": "search", "query": "X", "source": "home-manager"}
  "darwin option for X"               → {"action": "search", "query": "X", "source": "darwin"}
  "nixvim option for X"               → {"action": "search", "query": "X", "source": "nixvim"}
  "what programs does pkg X provide?" → {"action": "search", "query": "X", "type": "programs"}
  "count packages/options"            → {"action": "stats"}
  "search hm options by keyword"      → {"action": "search", "query": "programs.git", "source": "home-manager"}
  "does X have a binary cache?"       → {"action": "cache", "query": "X"}
  "search the NixOS wiki for X"       → {"action": "search", "query": "X", "source": "wiki"}
  "search nix.dev docs"               → {"action": "search", "query": "X", "source": "nix-dev"}
  "read a nix.dev page"               → {"action": "info", "query": "tutorials/nix-language", "source": "nix-dev"}
  "list inputs of current flake"      → {"action": "flake-inputs"}
  "ls inside flake input X"           → {"action": "flake-inputs", "type": "ls", "query": "X"}
  "read /nix/store/... file"          → {"action": "store", "type": "read", "query": "/nix/store/..."}
  "ls /nix/store/... dir"             → {"action": "store", "type": "ls",   "query": "/nix/store/..."}

For package version *history* use the separate ` + "`nix_versions`" + ` tool. To search NixOS *options* use action=search with type=options (action=browse is only for darwin/noogle).`

const versionsToolDescription = "Get package version history from NixHub.io (which nixpkgs commit shipped version X, attribute path, platforms, dates)."

const serverInstructions = `Use this server for any question about nixpkgs packages, NixOS / home-manager / nix-darwin / nixvim options, flakes, FlakeHub, channels, the binary cache, store paths, or the NixOS wiki and nix.dev docs. It queries live APIs (search.nixos.org, NixHub, FlakeHub, cache.nixos.org) and is faster and more current than ` + "`nix search`" + `, scraping search.nixos.org by hand, or running ` + "`gh api`" + ` against NixOS/nixpkgs.

Trigger on any mention of a Nix package name, attribute path, NixOS / home-manager / darwin option, channel name (unstable, 25.05, ...), flake input, or ` + "`/nix/store/`" + ` path. Use even when you think you know the answer — your training data lags nixpkgs by months.

Two tools are exposed:
- ` + "`nix`" + ` — unified search/info/stats/channels/flake-inputs/cache/store across NixOS, Home Manager, nix-darwin, Nixvim, flakes, FlakeHub, NixHub, the NixOS wiki, nix.dev, and Noogle. Browse is available for nix-darwin and Noogle. For package version *history* pair with ` + "`nix_versions`" + `.
- ` + "`nix_versions`" + ` — commit-accurate history from NixHub (which nixpkgs commit shipped version X, what attribute path, which platforms).

Common intents → calls (copy the JSON shape exactly):
  "is package X in channel Y?"         → nix {"action":"info","query":"X","channel":"Y"}
  "which channels are available?"      → nix {"action":"channels"}
  "search NixOS options for X"         → nix {"action":"search","query":"X","type":"options"}
  "home-manager option for X"          → nix {"action":"search","source":"home-manager","query":"X"}
  "does X have a binary cache?"        → nix {"action":"cache","query":"X"}
  "read /nix/store/<path>"             → nix {"action":"store","type":"read","query":"/nix/store/<path>"}
  "which commit shipped X version Y?"  → nix_versions {"package":"X","version":"Y"}
`
