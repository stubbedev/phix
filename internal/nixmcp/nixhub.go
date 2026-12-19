package nixmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stubbedev/phix/internal/storepath"
	"github.com/stubbedev/phix/internal/ui"
)

const (
	nixhubService   = "NixHub"
	nixhubRefGitHub = "github"
	shortRevLen     = 8
	programsShown   = 10
)

var hexCommit = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

type nixhubTimestamp struct {
	t  time.Time
	ok bool
}

func (ts *nixhubTimestamp) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	switch x := v.(type) {
	case float64:
		ts.t, ts.ok = time.Unix(int64(x), 0).UTC(), true
	case string:
		ts.t, ts.ok = parseISOTime(x)
	}
	return nil
}

type nixhubPlatforms []string

func (p *nixhubPlatforms) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		var name string
		if len(r) > 0 && r[0] == '"' {
			if err := json.Unmarshal(r, &name); err != nil {
				return err
			}
		} else {
			var obj struct {
				System string `json:"system"`
			}
			if err := json.Unmarshal(r, &obj); err != nil {
				return err
			}
			name = obj.System
		}
		if name != "" {
			out = append(out, name)
		}
	}
	*p = out
	return nil
}

type nixhubSystem struct {
	Programs         stringList `json:"programs"`
	AttrPaths        []string   `json:"attr_paths"`
	FlakeInstallable *struct {
		Ref struct {
			Type  string `json:"type"`
			Owner string `json:"owner"`
			Repo  string `json:"repo"`
			Rev   string `json:"rev"`
		} `json:"ref"`
		AttrPath string `json:"attr_path"`
	} `json:"flake_installable"`
	Outputs []struct {
		Path    string `json:"path"`
		Default bool   `json:"default"`
	} `json:"outputs"`
}

func (sys *nixhubSystem) flakeRef() string {
	fi := sys.FlakeInstallable
	if fi == nil || fi.Ref.Type != nixhubRefGitHub || fi.Ref.Owner == "" || fi.Ref.Repo == "" {
		return ""
	}
	rev := fi.Ref.Rev[:min(len(fi.Ref.Rev), shortRevLen)]
	return "github:" + fi.Ref.Owner + "/" + fi.Ref.Repo + "/" + rev + "#" + fi.AttrPath
}

func (sys *nixhubSystem) defaultOutputPath() string {
	for _, o := range sys.Outputs {
		if o.Default {
			return o.Path
		}
	}
	if len(sys.Outputs) > 0 {
		return sys.Outputs[0].Path
	}
	return ""
}

type nixhubSystems map[string]nixhubSystem

func (m nixhubSystems) names() []string { return slices.Sorted(maps.Keys(m)) }

func (m nixhubSystems) programs() []string {
	for _, name := range m.names() {
		if progs := m[name].Programs; len(progs) > 0 {
			return progs
		}
	}
	return nil
}

func (m nixhubSystems) attrPath() string {
	for _, name := range m.names() {
		if ap := m[name].AttrPaths; len(ap) > 0 {
			return ap[0]
		}
	}
	return ""
}

type nixhubRelease struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Summary     string          `json:"summary"`
	Description string          `json:"description"`
	License     string          `json:"license"`
	Homepage    string          `json:"homepage"`
	Platforms   nixhubPlatforms `json:"platforms"`
	CommitHash  string          `json:"commit_hash"`
	LastUpdated nixhubTimestamp `json:"last_updated"`
	Systems     nixhubSystems   `json:"systems"`
}

type nixhubResolved struct {
	Name    string        `json:"name"`
	Version string        `json:"version"`
	Systems nixhubSystems `json:"systems"`
}

func packageNotFound(name string) error {
	return fail(codeNotFound, fmt.Sprintf("Package '%s' not found", name))
}

func nixhubError(name string, err error) error {
	if hasStatus(err, http.StatusBadRequest) || hasStatus(err, http.StatusNotFound) {
		return packageNotFound(name)
	}
	return upstreamError(nixhubService, err)
}

func (s *Server) fetchNixhubPkg(ctx context.Context, name string) ([]nixhubRelease, error) {
	var releases []nixhubRelease
	if err := s.fetchJSON(ctx, get(nixhubAPI+"/v1/pkg", url.Values{"name": {name}}, jsonHeader, apiTimeout), &releases); err != nil {
		return nil, nixhubError(name, err)
	}
	if len(releases) == 0 {
		return nil, packageNotFound(name)
	}
	return releases, nil
}

func (s *Server) fetchNixhubResolve(ctx context.Context, name, version string) (nixhubResolved, error) {
	var data nixhubResolved
	q := url.Values{"name": {name}, "version": {version}}
	if err := s.fetchJSON(ctx, get(nixhubAPI+"/v2/resolve", q, jsonHeader, apiTimeout), &data); err != nil {
		return nixhubResolved{}, nixhubError(name, err)
	}
	return data, nil
}

func (s *Server) searchNixhub(ctx context.Context, c searchCmd) (string, error) {
	var data struct {
		TotalResults int `json:"total_results"`
		Results      []struct {
			Name        string          `json:"name"`
			Version     string          `json:"version"`
			Summary     string          `json:"summary"`
			Description string          `json:"description"`
			LastUpdated nixhubTimestamp `json:"last_updated"`
		} `json:"results"`
	}
	if err := s.fetchJSON(ctx, get(nixhubAPI+"/v2/search", url.Values{"q": {c.query}}, jsonHeader, apiTimeout), &data); err != nil {
		return "", upstreamError(nixhubService, err)
	}
	packages := data.Results
	if len(packages) == 0 {
		return fmt.Sprintf("No packages found on NixHub matching '%s'", c.query), nil
	}
	packages = packages[:min(len(packages), c.limit)]
	total := data.TotalResults
	if total == 0 {
		total = len(packages)
	}
	lines := make([]string, 0, 1+5*len(packages))
	lines = append(lines, fmt.Sprintf("Found %d of %d packages on NixHub matching '%s':\n", len(packages), total, c.query))
	for _, pkg := range packages {
		lines = append(lines, "* "+pkg.Name)
		if pkg.Version != "" {
			lines = append(lines, "  Version: "+pkg.Version)
		}
		if summary := firstNonEmpty(pkg.Summary, pkg.Description); summary != "" {
			lines = append(lines, "  "+truncate(summary, summaryWidth))
		}
		if pkg.LastUpdated.ok {
			lines = append(lines, "  Updated: "+pkg.LastUpdated.t.Format(dateLayout))
		}
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) infoNixhub(ctx context.Context, c infoCmd) (string, error) {
	releases, err := s.fetchNixhubPkg(ctx, c.query)
	if err != nil {
		return "", err
	}
	pkg := &releases[0]
	version := firstNonEmpty(pkg.Version, latestVersion)
	flakeRef, storePaths := s.nixhubResolveRefs(ctx, c.query, version)

	lines := []string{"Package: " + firstNonEmpty(pkg.Name, c.query), "Version: " + version}
	if pkg.Summary != "" {
		lines = append(lines, "Summary: "+pkg.Summary)
	}
	if pkg.Description != "" && pkg.Description != pkg.Summary {
		lines = append(lines, "Description: "+truncate(pkg.Description, 500))
	}
	lines = append(lines, "")
	if pkg.License != "" {
		lines = append(lines, "License: "+pkg.License)
	}
	if pkg.Homepage != "" {
		lines = append(lines, "Homepage: "+pkg.Homepage)
	}
	if progs := pkg.Systems.programs(); len(progs) > 0 {
		lines = append(lines, "Programs: "+formatProgramList(progs))
	}
	if len(pkg.Platforms) > 0 {
		lines = append(lines, "Platforms: "+strings.Join(slices.Sorted(slices.Values(pkg.Platforms)), ", "))
	}
	if flakeRef != "" {
		lines = append(lines, "", "Flake Reference:", "  "+flakeRef)
	}
	if len(storePaths) > 0 {
		lines = append(lines, "", "Store Paths:")
		lines = append(lines, storePaths...)
	}
	return strings.Join(lines, "\n"), nil
}

func (s *Server) nixhubResolveRefs(ctx context.Context, name, version string) (string, []string) {
	resolved, err := s.fetchNixhubResolve(ctx, name, version)
	if err != nil {
		return "", nil
	}
	flakeRef := ""
	var storePaths []string
	for _, sysName := range resolved.Systems.names() {
		sys := resolved.Systems[sysName]
		flakeRef = firstNonEmpty(flakeRef, sys.flakeRef())
		if path := sys.defaultOutputPath(); path != "" {
			storePaths = append(storePaths, "  "+sysName+": "+path)
		}
	}
	return flakeRef, storePaths
}

func formatProgramList(programs []string) string {
	s := strings.Join(programs[:min(len(programs), programsShown)], ", ")
	if len(programs) > programsShown {
		s += fmt.Sprintf(" ... (%d total)", len(programs))
	}
	return s
}

type cacheCmd struct {
	pkg     string
	version string
	system  string
}

func (c cacheCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	data, err := s.fetchNixhubResolve(ctx, c.pkg, c.version)
	if err != nil {
		return "", err
	}
	pkgName := firstNonEmpty(data.Name, c.pkg)
	pkgVersion := firstNonEmpty(data.Version, c.version)
	if data.Systems == nil {
		return "", fail(codeAPIError, "Invalid systems data from NixHub")
	}
	allSystems := data.Systems.names()
	if len(allSystems) == 0 {
		return "", fail(codeNotFound, fmt.Sprintf("No systems found for %s@%s", c.pkg, pkgVersion))
	}
	systems := allSystems
	if c.system != "" {
		if _, ok := data.Systems[c.system]; !ok {
			return "", fail(codeNotFound, fmt.Sprintf("System '%s' not available. Available: %s", c.system, strings.Join(allSystems, ", ")))
		}
		systems = []string{c.system}
	}

	sections := make([][]string, len(systems))
	var wg sync.WaitGroup
	for i, name := range systems {
		sys := data.Systems[name]
		wg.Go(func() { sections[i] = s.systemCacheStatus(ctx, name, sys.defaultOutputPath()) })
	}
	wg.Wait()
	lines := []string{fmt.Sprintf("Binary Cache Status: %s@%s", pkgName, pkgVersion), ""}
	for _, sec := range sections {
		lines = append(lines, sec...)
	}
	return joinTrimmed(lines), nil
}

func (s *Server) systemCacheStatus(ctx context.Context, system, storePath string) []string {
	lines := []string{"System: " + system}
	if storePath == "" {
		return append(lines, "  Store path: Not available", "  Status: UNKNOWN", "")
	}
	lines = append(lines, "  Store path: "+storePath)
	if !storepath.Valid(storePath) {
		return append(lines, "  Status: UNKNOWN (invalid store path)", "")
	}
	hash, _, _ := strings.Cut(strings.TrimPrefix(storePath, storepath.Dir), "-")

	var ni narInfo
	err := s.fetch(ctx, get(cacheNixosOrg+"/"+hash+".narinfo", nil, plainHeader, shortTimeout), func(r io.Reader) error {
		var err error
		ni, err = parseNarInfo(r)
		return err
	})
	switch {
	case err == nil:
		lines = append(lines, "  Status: CACHED")
		if ni.fileSize >= 0 {
			lines = append(lines, "  Download size: "+ui.Bytes(ni.fileSize))
		}
		if ni.narSize >= 0 {
			lines = append(lines, "  Unpacked size: "+ui.Bytes(ni.narSize))
		}
		if ni.compression != "" {
			lines = append(lines, "  Compression: "+ni.compression)
		}
	case hasStatus(err, http.StatusNotFound):
		lines = append(lines, "  Status: NOT CACHED")
	default:
		if se, ok := errors.AsType[*statusError](err); ok {
			lines = append(lines, fmt.Sprintf("  Status: UNKNOWN (HTTP %d)", se.status))
		} else {
			lines = append(lines, "  Status: UNKNOWN (cache check failed)")
		}
	}
	return append(lines, "")
}

type narInfo struct {
	fileSize    int64
	narSize     int64
	compression string
}

func parseNarInfo(r io.Reader) (narInfo, error) {
	ni := narInfo{fileSize: -1, narSize: -1}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "filesize":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				ni.fileSize = n
			}
		case "narsize":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				ni.narSize = n
			}
		case "compression":
			ni.compression = v
		}
	}
	return ni, sc.Err()
}

func (r *nixhubRelease) format() []string {
	lines := []string{"* " + firstNonEmpty(r.Version, "unknown")}
	if r.LastUpdated.ok {
		lines = append(lines, "  Updated: "+r.LastUpdated.t.Format(dateLayout))
	}
	if len(r.Platforms) > 0 {
		lines = append(lines, "  Platforms: "+platformSummary(r.Platforms))
	}
	return append(lines, r.commitLines("  ")...)
}

func (r *nixhubRelease) commitLines(indent string) []string {
	if !hexCommit.MatchString(r.CommitHash) {
		return nil
	}
	lines := []string{indent + "Nixpkgs commit: " + r.CommitHash}
	if attr := r.Systems.attrPath(); attr != "" {
		lines = append(lines, "  Attribute: "+attr)
	}
	return lines
}

func platformSummary(platforms []string) string {
	hasLinux := slices.ContainsFunc(platforms, func(p string) bool { return strings.Contains(p, "linux") })
	hasDarwin := slices.ContainsFunc(platforms, func(p string) bool { return strings.Contains(p, "darwin") })
	switch {
	case hasLinux && hasDarwin:
		return "Linux and macOS"
	case hasLinux:
		return "Linux"
	case hasDarwin:
		return "macOS"
	default:
		sorted := slices.Sorted(slices.Values(platforms))
		return strings.Join(slices.Compact(sorted), ", ")
	}
}
