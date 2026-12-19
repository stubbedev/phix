package nixmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	wikiService      = "Wiki"
	wikiExtractWidth = 1500
)

func wikiPageURL(title string) string {
	return wikiPageBase + url.PathEscape(strings.ReplaceAll(title, " ", "_"))
}

func (s *Server) searchWiki(ctx context.Context, c searchCmd) (string, error) {
	var data struct {
		Query struct {
			Search []struct {
				Title     string `json:"title"`
				Snippet   string `json:"snippet"`
				Wordcount int    `json:"wordcount"`
			} `json:"search"`
		} `json:"query"`
	}
	q := url.Values{
		"action": {"query"}, "list": {"search"}, "srsearch": {strings.ReplaceAll(c.query, "-", " ")},
		"format": {"json"}, "utf8": {"1"}, "srlimit": {strconv.Itoa(c.limit)},
	}
	if err := s.fetchJSON(ctx, get(wikiAPI, q, plainHeader, apiTimeout), &data); err != nil {
		return "", upstreamError(wikiService, err)
	}
	found := data.Query.Search
	if len(found) == 0 {
		return fmt.Sprintf("No wiki articles found matching '%s'", c.query), nil
	}
	lines := make([]string, 0, 1+5*len(found))
	lines = append(lines, fmt.Sprintf("Found %d wiki articles matching '%s':\n", len(found), c.query))
	for _, item := range found {
		lines = append(lines, "* "+item.Title, "  "+wikiPageURL(item.Title))
		if snip := stripHTML(item.Snippet); snip != "" {
			lines = append(lines, "  "+truncate(snip, summaryWidth))
		}
		if item.Wordcount > 0 {
			lines = append(lines, "  ("+comma(item.Wordcount)+" words)")
		}
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) infoWiki(ctx context.Context, c infoCmd) (string, error) {
	var data struct {
		Query struct {
			Pages map[string]struct {
				Title   string          `json:"title"`
				Extract string          `json:"extract"`
				Missing json.RawMessage `json:"missing"`
			} `json:"pages"`
		} `json:"query"`
	}
	q := url.Values{
		"action": {"query"}, "titles": {c.query}, "prop": {"extracts|info"},
		"exintro": {"1"}, "explaintext": {"1"}, "format": {"json"},
	}
	if err := s.fetchJSON(ctx, get(wikiAPI, q, plainHeader, apiTimeout), &data); err != nil {
		return "", upstreamError(wikiService, err)
	}
	notFound := fail(codeNotFound, fmt.Sprintf("Wiki page '%s' not found", c.query))
	if len(data.Query.Pages) != 1 {
		return "", notFound
	}
	for _, page := range data.Query.Pages {
		if page.Missing != nil {
			return "", notFound
		}
		title := firstNonEmpty(page.Title, c.query)
		lines := []string{"Wiki: " + title, "URL: " + wikiPageURL(title), ""}
		if page.Extract != "" {
			lines = append(lines, truncate(page.Extract, wikiExtractWidth))
		}
		return strings.Join(lines, "\n"), nil
	}
	return "", notFound
}
