package nixmcp

import (
	"context"
	"strings"
)

type source int

const (
	sourceNixOS source = iota
	sourceHomeManager
	sourceDarwin
	sourceFlakes
	sourceFlakeHub
	sourceNixvim
	sourceWiki
	sourceNixDev
	sourceNoogle
	sourceNixHub
	sourceCount
)

var sourceNames = nameTable[source]{
	"nixos", "home-manager", "darwin", "flakes", "flakehub", "nixvim", "wiki", "nix-dev", "noogle", "nixhub",
}

func (s source) String() string { return sourceNames[s] }

type sourceSpec struct {
	search      func(*Server, context.Context, searchCmd) (string, error)
	info        func(*Server, context.Context, infoCmd) (string, error)
	stats       func(*Server, context.Context, statsCmd) (string, error)
	browse      func(*Server, context.Context, browseCmd) (string, error)
	browseHint  string
	unavailable string
	kinded      bool
}

func hasInfo(sp sourceSpec) bool { return sp.info != nil }

func hasStats(sp sourceSpec) bool { return sp.stats != nil }

func hasBrowse(sp sourceSpec) bool { return sp.browse != nil }

var sourceSpecs = [sourceCount]sourceSpec{
	sourceNixOS: {
		search: (*Server).searchNixOS,
		info:   (*Server).infoNixOS,
		stats:  (*Server).statsNixOS,
		browseHint: "action=browse is not for NixOS. To search NixOS options, use: " +
			`{"action": "search", "query": "nginx", "type": "options"}. ` +
			"To get a specific option's details, use: " +
			`{"action": "info", "query": "services.nginx.enable", "type": "option"}.`,
		kinded: true,
	},
	sourceHomeManager: {
		search: (*Server).searchHomeManager,
		info:   (*Server).infoHomeManager,
		stats:  (*Server).statsHomeManager,
		browseHint: "action=browse is not available for source=home-manager via search.nixos.org. " +
			"Use action=search with source=home-manager and an option-name fragment or keyword.",
	},
	sourceDarwin: {
		search: (*Server).searchDarwin,
		info:   (*Server).infoDarwin,
		stats:  (*Server).statsDarwin,
		browse: (*Server).browseDarwin,
	},
	sourceFlakes: {
		search: (*Server).searchFlakes,
		stats:  (*Server).statsFlakes,
	},
	sourceFlakeHub: {
		search: (*Server).searchFlakehub,
		info:   (*Server).infoFlakehub,
		stats:  (*Server).statsFlakehub,
	},
	sourceNixvim: {
		unavailable: "Nixvim option search is unavailable: upstream switched to a binary, WASM-decoded search " +
			"index with no queryable JSON/API. Browse " + nixvimSearch + " instead.",
	},
	sourceWiki: {
		search: (*Server).searchWiki,
		info:   (*Server).infoWiki,
	},
	sourceNixDev: {
		search: (*Server).searchNixdev,
		info:   (*Server).infoNixdev,
	},
	sourceNoogle: {
		search: (*Server).searchNoogle,
		info:   (*Server).infoNoogle,
		stats:  (*Server).statsNoogle,
		browse: (*Server).browseNoogle,
	},
	sourceNixHub: {
		search: (*Server).searchNixhub,
		info:   (*Server).infoNixhub,
	},
}

func sourcesWith(has func(sourceSpec) bool) string {
	names := make([]string, 0, sourceCount)
	for src, spec := range sourceSpecs {
		if spec.unavailable == "" && has(spec) {
			names = append(names, source(src).String())
		}
	}
	return strings.Join(names, ", ")
}

type searchCmd struct {
	source  source
	kind    searchKind
	query   string
	limit   int
	channel string
}

func (c searchCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	return sourceSpecs[c.source].search(s, ctx, c)
}

type infoCmd struct {
	source  source
	kind    infoKind
	query   string
	channel string
}

func (c infoCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	return sourceSpecs[c.source].info(s, ctx, c)
}

type statsCmd struct {
	source  source
	channel string
}

func (c statsCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	return sourceSpecs[c.source].stats(s, ctx, c)
}

type browseCmd struct {
	source source
	prefix string
}

func (c browseCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	return sourceSpecs[c.source].browse(s, ctx, c)
}
