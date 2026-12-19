package nixmcp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const flakehubService = "FlakeHub"

func flakehubPage(org, project string) string { return flakehubWeb + "/flake/" + org + "/" + project }

func (s *Server) searchFlakehub(ctx context.Context, c searchCmd) (string, error) {
	var flakes []struct {
		Org         string   `json:"org"`
		Project     string   `json:"project"`
		Description string   `json:"description"`
		Labels      []string `json:"labels"`
	}
	if err := s.fetchJSON(ctx, get(flakehubAPI+"/search", url.Values{"q": {c.query}}, jsonHeader, apiTimeout), &flakes); err != nil {
		return "", upstreamError(flakehubService, err)
	}
	if len(flakes) == 0 {
		return fmt.Sprintf("No flakes found on FlakeHub matching '%s'", c.query), nil
	}
	flakes = flakes[:min(len(flakes), c.limit)]

	lines := make([]string, 0, 1+5*len(flakes))
	lines = append(lines, fmt.Sprintf("Found %d flakes on FlakeHub matching '%s':\n", len(flakes), c.query))
	for _, f := range flakes {
		lines = append(lines, "* "+f.Org+"/"+f.Project)
		if f.Description != "" {
			lines = append(lines, "  "+truncate(collapseSpace(f.Description), summaryWidth))
		}
		if len(f.Labels) > 0 {
			lines = append(lines, "  Labels: "+strings.Join(f.Labels[:min(len(f.Labels), 5)], ", "))
		}
		lines = append(lines, "  "+flakehubPage(f.Org, f.Project), "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) infoFlakehub(ctx context.Context, c infoCmd) (string, error) {
	org, project, ok := strings.Cut(c.query, "/")
	if !ok {
		return "", fail(codeError, "FlakeHub flake name must be in 'org/project' format (e.g., 'NixOS/nixpkgs')")
	}
	var vi struct {
		Description       string `json:"description"`
		SimplifiedVersion string `json:"simplified_version"`
		Version           string `json:"version"`
		Revision          string `json:"revision"`
		CommitCount       int64  `json:"commit_count"`
		Visibility        string `json:"visibility"`
		PublishedAt       string `json:"published_at"`
		Mirrored          bool   `json:"mirrored"`
		PrettyDownloadURL string `json:"pretty_download_url"`
		DownloadURL       string `json:"download_url"`
	}
	err := s.fetchJSON(ctx, get(flakehubAPI+"/version/"+url.PathEscape(org)+"/"+url.PathEscape(project)+"/*", nil, jsonHeader, apiTimeout), &vi)
	switch {
	case hasStatus(err, http.StatusNotFound):
		return "", fail(codeNotFound, fmt.Sprintf("Flake '%s' not found on FlakeHub", c.query))
	case err != nil:
		return "", upstreamError(flakehubService, err)
	}

	lines := []string{"FlakeHub Flake: " + org + "/" + project}
	if vi.Description != "" {
		lines = append(lines, "Description: "+vi.Description)
	}
	if v := firstNonEmpty(vi.SimplifiedVersion, vi.Version); v != "" {
		lines = append(lines, "Latest Version: "+v)
	}
	if vi.Revision != "" {
		lines = append(lines, "Revision: "+vi.Revision)
	}
	if vi.CommitCount != 0 {
		lines = append(lines, "Commits: "+comma(vi.CommitCount))
	}
	if vi.Visibility != "" {
		lines = append(lines, "Visibility: "+vi.Visibility)
	}
	if t, ok := parseISOTime(vi.PublishedAt); ok {
		lines = append(lines, "Published: "+t.UTC().Format(dateTimeLayout)+" UTC")
	}
	if vi.Mirrored {
		lines = append(lines, "Source: Mirrored from GitHub")
	}
	if dl := firstNonEmpty(vi.PrettyDownloadURL, vi.DownloadURL); dl != "" {
		lines = append(lines, "Download: "+dl)
	}
	lines = append(lines, "FlakeHub URL: "+flakehubPage(org, project))
	return strings.Join(lines, "\n"), nil
}

func (s *Server) statsFlakehub(ctx context.Context, _ statsCmd) (string, error) {
	var flakes []struct {
		Org    string   `json:"org"`
		Labels []string `json:"labels"`
	}
	if err := s.fetchJSON(ctx, get(flakehubAPI+"/flakes", nil, jsonHeader, apiTimeout), &flakes); err != nil {
		return "", upstreamError(flakehubService, err)
	}
	orgs := map[string]int{}
	labels := map[string]int{}
	for _, f := range flakes {
		orgs[firstNonEmpty(f.Org, "unknown")]++
		for _, l := range f.Labels {
			labels[l]++
		}
	}
	lines := []string{
		"FlakeHub Statistics:",
		"* Total flakes: " + comma(len(flakes)),
		"* Organizations: " + comma(len(orgs)),
		"* Top organizations:",
	}
	for _, e := range topN(orgs, 5) {
		lines = append(lines, "  - "+e.key+": "+comma(e.val)+" flakes")
	}
	if len(labels) > 0 {
		lines = append(lines, "* Top labels:")
		for _, e := range topN(labels, 5) {
			lines = append(lines, "  - "+e.key+": "+comma(e.val)+" flakes")
		}
	}
	lines = append(lines, "\nFlakeHub URL: "+flakehubWeb+"/")
	return strings.Join(lines, "\n"), nil
}
