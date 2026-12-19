package nixmcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	channelUnstable     = "unstable"
	channelStable       = "stable"
	channelBeta         = "beta"
	channelBranchPrefix = "nixos-"
	branchHeadTTL       = 10 * time.Minute
)

var fallbackChannels = map[string]string{
	channelUnstable: "latest-48-nixos-unstable",
	channelStable:   "latest-48-nixos-26.05",
	"26.05":         "latest-48-nixos-26.05",
	"25.11":         "latest-48-nixos-25.11",
	channelBeta:     "latest-48-nixos-26.05",
}

var (
	channelAliasRE = regexp.MustCompile(`^latest-([0-9]+)-nixos-(unstable|[0-9]+\.[0-9]+)$`)
	releaseRE      = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	commitInIndex  = regexp.MustCompile(`-([0-9a-f]{40})$`)
)

type channelData struct {
	documents map[string]int64
	resolved  map[string]string
}

func (s *Server) loadChannels(ctx context.Context) (channelData, error) {
	documents, err := s.discoverAvailable(ctx)
	if err != nil {
		return channelData{}, err
	}
	if len(documents) == 0 {
		return channelData{}, errors.New("channel discovery found no populated index")
	}
	return channelData{documents: documents, resolved: resolveChannels(documents)}, nil
}

func (s *Server) discoverAvailable(ctx context.Context) (map[string]int64, error) {
	aliases, err := s.discoverChannelAliases(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing search.nixos.org index aliases: %w", err)
	}
	var mu sync.Mutex
	documents := make(map[string]int64, len(aliases))
	var wg sync.WaitGroup
	for _, alias := range aliases {
		wg.Go(func() {
			count, err := s.esCount(ctx, alias, esMatchAll())
			if err != nil || count == 0 {
				return
			}
			mu.Lock()
			documents[alias] = count
			mu.Unlock()
		})
	}
	wg.Wait()
	return documents, nil
}

func (s *Server) discoverChannelAliases(ctx context.Context) ([]string, error) {
	var entries []struct {
		Alias string `json:"alias"`
	}
	c := get(esAliasesURL, url.Values{"format": {"json"}}, esHeader, esTimeout)
	if err := s.fetchJSON(ctx, c, &entries); err != nil {
		return nil, err
	}
	aliases := make([]string, 0, len(entries))
	for _, entry := range entries {
		alias := strings.TrimSpace(entry.Alias)
		if channelAliasRE.MatchString(alias) && !slices.Contains(aliases, alias) {
			aliases = append(aliases, alias)
		}
	}
	return aliases, nil
}

type releaseVersion struct{ major, minor int }

func parseRelease(s string) (releaseVersion, bool) {
	major, minor, ok := strings.Cut(s, ".")
	if !ok {
		return releaseVersion{}, false
	}
	ma, err1 := strconv.Atoi(major)
	mi, err2 := strconv.Atoi(minor)
	return releaseVersion{ma, mi}, err1 == nil && err2 == nil
}

func resolveChannels(documents map[string]int64) map[string]string {
	type candidate struct {
		generation int
		index      string
	}
	byChannel := map[string]candidate{}
	for index := range documents {
		m := channelAliasRE.FindStringSubmatch(index)
		if m == nil {
			continue
		}
		gen, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		if existing, ok := byChannel[m[2]]; !ok || gen > existing.generation {
			byChannel[m[2]] = candidate{generation: gen, index: index}
		}
	}

	resolved := make(map[string]string, len(byChannel)+2)
	var newest releaseVersion
	newestName := ""
	for name, c := range byChannel {
		resolved[name] = c.index
		v, ok := parseRelease(name)
		if ok && (newestName == "" || cmp.Or(cmp.Compare(v.major, newest.major), cmp.Compare(v.minor, newest.minor)) > 0) {
			newest, newestName = v, name
		}
	}
	if newestName != "" {
		resolved[channelStable] = resolved[newestName]
		resolved[channelBeta] = resolved[newestName]
	}
	if len(resolved) == 0 {
		return maps.Clone(fallbackChannels)
	}
	return resolved
}

func (s *Server) resolvedChannels(ctx context.Context) (channelData, bool) {
	cd, err := s.channels.get(ctx)
	if err != nil {
		return channelData{resolved: fallbackChannels}, false
	}
	return cd, true
}

func (s *Server) channelIndex(ctx context.Context, channel string) (string, error) {
	cd, _ := s.resolvedChannels(ctx)
	if index, ok := cd.resolved[channel]; ok {
		return index, nil
	}
	return "", fail(codeError, fmt.Sprintf("Invalid channel '%s'. %s", channel, channelSuggestions(cd.resolved, channel)))
}

func channelSuggestions(channels map[string]string, invalid string) string {
	available := slices.Sorted(maps.Keys(channels))
	inv := strings.ToLower(invalid)
	var suggestions []string
	for _, ch := range available {
		l := strings.ToLower(ch)
		if strings.Contains(l, inv) || strings.Contains(inv, l) {
			suggestions = append(suggestions, ch)
		}
	}
	if len(suggestions) == 0 {
		for _, ch := range []string{channelUnstable, channelStable, channelBeta} {
			if _, ok := channels[ch]; ok {
				suggestions = append(suggestions, ch)
			}
		}
		for _, ch := range available {
			if releaseRE.MatchString(ch) {
				suggestions = append(suggestions, ch)
			}
		}
	}
	if len(suggestions) == 0 {
		suggestions = available[:min(4, len(available))]
	}
	return "Available channels: " + strings.Join(suggestions, ", ")
}

func channelRelease(index string) string {
	if m := channelAliasRE.FindStringSubmatch(index); m != nil {
		return m[2]
	}
	return ""
}

func channelToBranch(name, index string) string {
	switch {
	case strings.Contains(name, channelUnstable) || strings.Contains(index, channelUnstable):
		return channelBranchPrefix + channelUnstable
	case name == channelStable || name == channelBeta:
		if release := channelRelease(index); releaseRE.MatchString(release) {
			return channelBranchPrefix + release
		}
		return ""
	case releaseRE.MatchString(name):
		return channelBranchPrefix + name
	default:
		return ""
	}
}

type revisionSource int

const (
	revisionNone revisionSource = iota
	revisionIndexed
	revisionBranchHead
)

type branchHeads struct {
	mu    sync.Mutex
	memos map[string]*memo[string]
}

func newBranchHeads() *branchHeads { return &branchHeads{memos: map[string]*memo[string]{}} }

func (s *Server) branchHead(ctx context.Context, branch string) (string, error) {
	s.branchHeads.mu.Lock()
	m, ok := s.branchHeads.memos[branch]
	if !ok {
		m = newMemo(branchHeadTTL, s.now, func(ctx context.Context) (string, error) {
			var data struct {
				SHA string `json:"sha"`
			}
			if err := s.fetchJSON(ctx, get(githubCommits+branch, nil, githubHeader, shortTimeout), &data); err != nil {
				return "", err
			}
			if data.SHA == "" {
				return "", fmt.Errorf("GitHub returned no commit for %s", branch)
			}
			return data.SHA, nil
		})
		s.branchHeads.memos[branch] = m
	}
	s.branchHeads.mu.Unlock()
	return m.get(ctx)
}

func (s *Server) channelRevision(ctx context.Context, name, index string) (string, revisionSource) {
	if m := commitInIndex.FindStringSubmatch(index); m != nil {
		return m[1], revisionIndexed
	}
	branch := channelToBranch(name, index)
	if branch == "" {
		return "", revisionNone
	}
	sha, err := s.branchHead(ctx, branch)
	if err != nil {
		return "", revisionNone
	}
	return sha, revisionBranchHead
}

type channelsCmd struct{}

func (channelsCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	cd, discovered := s.resolvedChannels(ctx)
	names := slices.Sorted(maps.Keys(cd.resolved))
	lines := make([]string, 0, 2+5*len(names))
	if !discovered {
		lines = append(lines, "WARNING: Using fallback channels (API discovery failed)\n")
	}
	lines = append(lines, "NixOS Channels:\n")
	for _, name := range names {
		index := cd.resolved[name]
		status := "Unavailable (Unknown)"
		if docs, ok := cd.documents[index]; ok {
			status = "Available (" + comma(docs) + " documents)"
		}
		label := "* " + name
		if release := channelRelease(index); name == channelStable && release != "" {
			label += " (current: " + release + ")"
		}
		lines = append(lines, label+" -> "+index, "  Status: "+status)
		if branch := channelToBranch(name, index); branch != "" {
			lines = append(lines, "  Branch: "+branch)
		}
		switch rev, src := s.channelRevision(ctx, name, index); src {
		case revisionIndexed:
			lines = append(lines, "  Revision (indexed): "+rev)
		case revisionBranchHead:
			lines = append(lines, "  Branch HEAD: "+rev+" (upstream; may be ahead of indexed data)")
		case revisionNone:
		}
		lines = append(lines, "")
	}
	lines = append(lines,
		"Note: 'stable' always points to current stable release. "+
			"'Revision (indexed)' is the exact commit the search index was built from "+
			"(safe to compare against `nix_versions`). 'Branch HEAD' is the upstream "+
			"branch tip, fetched best-effort from GitHub and cached for up to "+
			strconv.Itoa(int(branchHeadTTL.Minutes()))+" minutes per process — it may be a few commits ahead of the "+
			"indexed data or a few minutes stale from the upstream ref.")
	return joinTrimmed(lines), nil
}
