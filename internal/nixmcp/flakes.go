package nixmcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	flakeIndexPrefix  = "latest-"
	flakeIndexSuffix  = "-group-manual"
	flakeIndexMinGen  = 44
	flakeIndexMaxGen  = 64
	flakeHitsPerFlake = 5
	flakesUnavailable = "Flake indices not found. Flake search may be temporarily unavailable."
)

func flakeIndexName(generation int) string {
	return flakeIndexPrefix + strconv.Itoa(generation) + flakeIndexSuffix
}

func (s *Server) discoverFlakeIndex(ctx context.Context) (string, error) {
	var mu sync.Mutex
	best := -1
	var wg sync.WaitGroup
	for gen := flakeIndexMinGen; gen <= flakeIndexMaxGen; gen++ {
		wg.Go(func() {
			if c, err := s.esCount(ctx, flakeIndexName(gen), esTypeIs(docTypePackage)); err == nil && c > 0 {
				mu.Lock()
				best = max(best, gen)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if best < 0 {
		return "", errors.New("no flake index found")
	}
	return flakeIndexName(best), nil
}

type flakeEntry struct {
	name        string
	description string
	owner       string
	repo        string
	url         string
	packages    map[string]struct{}
}

type flakeCollector struct {
	order  []string
	flakes map[string]*flakeEntry
}

func (c *flakeCollector) add(key string, e flakeEntry) *flakeEntry {
	if existing, ok := c.flakes[key]; ok {
		return existing
	}
	e.packages = map[string]struct{}{}
	c.flakes[key] = &e
	c.order = append(c.order, key)
	return &e
}

func (c *flakeCollector) addHit(src *esSource) {
	flakeName := strings.TrimSpace(src.FlakeName)
	if flakeName == "" && src.PackagePname == "" {
		return
	}
	desc := firstNonEmpty(src.FlakeDescription, src.PackageDescription)
	var entry *flakeEntry
	switch r := src.FlakeResolved; {
	case r != nil && (r.Owner != "" || r.Repo != "" || r.URL != ""):
		key, displayName := flakeKeyAndName(flakeName, src.PackagePname, r.Owner, r.Repo, r.URL)
		entry = c.add(key, flakeEntry{name: displayName, description: desc, owner: r.Owner, repo: r.Repo, url: r.URL})
	case flakeName != "":
		entry = c.add(flakeName, flakeEntry{name: flakeName, description: desc})
	default:
		return
	}
	if src.PackageAttrName != "" {
		entry.packages[src.PackageAttrName] = struct{}{}
	}
}

func flakeKeyAndName(flakeName, packagePname, owner, repo, urlv string) (key, displayName string) {
	switch {
	case owner != "" && repo != "":
		return owner + "/" + repo, firstNonEmpty(flakeName, repo, packagePname)
	case urlv != "":
		base := strings.TrimSuffix(strings.TrimRight(urlv, "/"), ".git")
		base = base[strings.LastIndexByte(base, '/')+1:]
		return urlv, firstNonEmpty(flakeName, base, packagePname)
	default:
		k := firstNonEmpty(flakeName, packagePname)
		return k, k
	}
}

func flakeQuery(query string) esClause {
	if strings.TrimSpace(query) == "" || query == "*" {
		return esMatchAll()
	}
	return esBool{
		Should: []esClause{
			esMatchBoost(fieldFlakeName, query, 3),
			esMatchBoost(fieldFlakeDescription, query, 2),
			esMatchBoost(fieldPackagePname, query, 1.5),
			esMatch(fieldPackageDescription, query),
			esWildcardBoost(fieldFlakeName, "*"+query+"*", 2.5),
			esWildcardBoost(fieldPackagePname, "*"+query+"*", 1),
			esPrefixBoost(fieldFlakeName, query, 2),
		},
		MinimumShouldMatch: 1,
	}.clause()
}

func (s *Server) searchFlakes(ctx context.Context, c searchCmd) (string, error) {
	idx, err := s.flakeIndex.get(ctx)
	if err != nil {
		return "", failWith(codeError, flakesUnavailable, err)
	}
	hits, err := s.esSearch(ctx, idx, esSearchRequest{
		Query: esBool{
			Filter: []esClause{esTypeIs(docTypePackage)},
			Must:   []esClause{flakeQuery(c.query)},
		}.clause(),
		Size:           c.limit * flakeHitsPerFlake,
		TrackTotalHits: true,
	})
	switch {
	case hasStatus(err, http.StatusNotFound):
		return "", fail(codeError, flakesUnavailable)
	case err != nil:
		return "", upstreamError(nixosSearchService, err)
	case len(hits.Hits) == 0:
		return fmt.Sprintf("No flakes found matching '%s'", c.query), nil
	}

	col := &flakeCollector{flakes: map[string]*flakeEntry{}}
	for i := range hits.Hits {
		col.addHit(&hits.Hits[i].Source)
	}

	lines := make([]string, 0, 1+6*len(col.order))
	if hits.Total.Value > int64(len(col.flakes)) {
		lines = append(lines, fmt.Sprintf("Found %s matches (%d unique flakes) for '%s':\n", comma(hits.Total.Value), len(col.flakes), c.query))
	} else {
		lines = append(lines, fmt.Sprintf("Found %d flakes matching '%s':\n", len(col.flakes), c.query))
	}
	for _, key := range col.order {
		f := col.flakes[key]
		lines = append(lines, "* "+f.name)
		if f.owner != "" && f.repo != "" {
			lines = append(lines, "  Repository: "+f.owner+"/"+f.repo)
		} else if f.url != "" {
			lines = append(lines, "  URL: "+f.url)
		}
		if f.description != "" {
			lines = append(lines, "  "+truncate(f.description, 200))
		}
		if len(f.packages) > 0 {
			pkgs := slices.Sorted(maps.Keys(f.packages))
			if len(pkgs) > 5 {
				lines = append(lines, fmt.Sprintf("  Packages: %s, ... (%d total)", strings.Join(pkgs[:5], ", "), len(pkgs)))
			} else {
				lines = append(lines, "  Packages: "+strings.Join(pkgs, ", "))
			}
		}
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) statsFlakes(ctx context.Context, _ statsCmd) (string, error) {
	idx, err := s.flakeIndex.get(ctx)
	if err != nil {
		return "", failWith(codeError, "Flake indices not found", err)
	}
	total, err := s.esCount(ctx, idx, esTypeIs(docTypePackage))
	if err != nil {
		return "", upstreamError(nixosSearchService, err)
	}
	return "NixOS Flakes Statistics:\n* Available packages: " + comma(total), nil
}
