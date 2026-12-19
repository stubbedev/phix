package nixmcp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	nixdevService     = "nix.dev"
	nixdevMaxMDBytes  = 200 * 1024
	nixdevIndexPrefix = "Search.setIndex("
	nixdevSourcesPath = "/_sources/"
	nixdevPageSuffix  = ".html"
	nixdevSourceExt   = ".md"
	truncatedMarker   = "[truncated]"

	nixdevExactScore     = 2
	nixdevSubstringScore = 1
	nixdevTitleScore     = 5
)

type nixdevDoc struct {
	name       string
	title      string
	titleLower string
}

type nixdevTerm struct {
	term string
	docs []int
}

type nixdevIndex struct {
	docs  []nixdevDoc
	terms []nixdevTerm
}

type docRefs []int

func (d *docRefs) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, (*[]int)(d))
	}
	var id int
	if err := json.Unmarshal(b, &id); err != nil {
		return err
	}
	*d = docRefs{id}
	return nil
}

func (s *Server) loadNixdev(ctx context.Context) (*nixdevIndex, error) {
	var idx *nixdevIndex
	err := s.fetch(ctx, get(nixdevIndexURL, nil, plainHeader, pageTimeout), func(r io.Reader) error {
		var err error
		idx, err = decodeNixdevIndex(r)
		return err
	})
	return idx, err
}

func decodeNixdevIndex(r io.Reader) (*nixdevIndex, error) {
	br := bufio.NewReader(r)
	head, err := br.Peek(len(nixdevIndexPrefix) + 64)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("reading the nix.dev index: %w", err)
	}
	skip := bytes.Index(head, []byte(nixdevIndexPrefix))
	if skip < 0 || len(bytes.TrimSpace(head[:skip])) > 0 {
		return nil, errors.New("parsing the nix.dev search index: unexpected format")
	}
	if _, err := br.Discard(skip + len(nixdevIndexPrefix)); err != nil {
		return nil, fmt.Errorf("reading the nix.dev index: %w", err)
	}
	var raw struct {
		Docnames []string           `json:"docnames"`
		Titles   []string           `json:"titles"`
		Terms    map[string]docRefs `json:"terms"`
	}
	if err := json.NewDecoder(br).Decode(&raw); err != nil {
		return nil, fmt.Errorf("parsing the nix.dev search index: %w", err)
	}
	if len(raw.Docnames) != len(raw.Titles) {
		return nil, fmt.Errorf("parsing the nix.dev search index: %d docnames but %d titles", len(raw.Docnames), len(raw.Titles))
	}
	idx := &nixdevIndex{docs: make([]nixdevDoc, len(raw.Docnames)), terms: make([]nixdevTerm, 0, len(raw.Terms))}
	for i, name := range raw.Docnames {
		idx.docs[i] = nixdevDoc{name: name, title: raw.Titles[i], titleLower: strings.ToLower(raw.Titles[i])}
	}
	for term, docs := range raw.Terms {
		for _, id := range docs {
			if id < 0 || id >= len(idx.docs) {
				return nil, fmt.Errorf("parsing the nix.dev search index: term %q refers to document %d of %d", term, id, len(idx.docs))
			}
		}
		idx.terms = append(idx.terms, nixdevTerm{term: term, docs: docs})
	}
	slices.SortFunc(idx.terms, func(a, b nixdevTerm) int { return strings.Compare(a.term, b.term) })
	return idx, nil
}

func (idx *nixdevIndex) rank(query string) []int {
	ql := strings.ToLower(query)
	scores := make([]int, len(idx.docs))
	for qt := range strings.FieldsSeq(ql) {
		for _, t := range idx.terms {
			var add int
			switch {
			case t.term == qt:
				add = nixdevExactScore
			case strings.Contains(t.term, qt):
				add = nixdevSubstringScore
			default:
				continue
			}
			for _, id := range t.docs {
				scores[id] += add
			}
		}
	}
	for i, d := range idx.docs {
		if strings.Contains(d.titleLower, ql) {
			scores[i] += nixdevTitleScore
		}
	}
	ids := make([]int, 0, len(scores))
	for id, sc := range scores {
		if sc > 0 {
			ids = append(ids, id)
		}
	}
	slices.SortStableFunc(ids, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
	return ids
}

func (s *Server) searchNixdev(ctx context.Context, c searchCmd) (string, error) {
	idx, err := s.nixdev.get(ctx)
	if err != nil {
		return "", upstreamError(nixdevService, err)
	}
	ids := idx.rank(c.query)
	if len(ids) == 0 {
		return fmt.Sprintf("No nix.dev documentation found matching '%s'", c.query), nil
	}
	ids = ids[:min(len(ids), c.limit)]
	lines := make([]string, 0, 1+3*len(ids))
	lines = append(lines, fmt.Sprintf("Found %d nix.dev docs matching '%s':\n", len(ids), c.query))
	for _, id := range ids {
		d := idx.docs[id]
		lines = append(lines, "* "+d.title, "  "+nixdevBaseURL+"/"+d.name, "")
	}
	return joinTrimmed(lines), nil
}

func normalizeNixdevDocname(query string) string {
	name := strings.TrimSpace(query)
	if unescaped, err := url.QueryUnescape(name); err == nil {
		name = unescaped
	}
	name = strings.TrimPrefix(name, nixdevBaseURL)
	if i := strings.IndexAny(name, "#?"); i >= 0 {
		name = name[:i]
	}
	name = strings.TrimPrefix(name, "/")
	return strings.TrimSuffix(name, nixdevPageSuffix)
}

func extractNixdevTitle(body, fallback string) string {
	for raw := range strings.SplitSeq(body, "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(raw), "# "); ok {
			return firstNonEmpty(strings.TrimSpace(t), fallback)
		}
	}
	return fallback
}

func (s *Server) infoNixdev(ctx context.Context, c infoCmd) (string, error) {
	docname := normalizeNixdevDocname(c.query)
	if docname == "" {
		return "", fail(codeError, "Empty docname after normalization")
	}
	if slices.Contains(strings.Split(docname, "/"), "..") {
		return "", fail(codeError, "Invalid docname: path traversal not allowed")
	}
	var body []byte
	err := s.fetch(ctx, get(nixdevBaseURL+nixdevSourcesPath+docname+nixdevSourceExt, nil, plainHeader, apiTimeout), func(r io.Reader) error {
		var err error
		body, err = io.ReadAll(io.LimitReader(r, nixdevMaxMDBytes+1))
		return err
	})
	switch {
	case hasStatus(err, http.StatusNotFound):
		return "", fail(codeNotFound, "nix.dev page not found: "+docname)
	case err != nil:
		return "", upstreamError(nixdevService, err)
	}
	truncated := len(body) > nixdevMaxMDBytes
	if truncated {
		body = body[:nixdevMaxMDBytes]
	}
	text := strings.ToValidUTF8(string(body), "")
	lines := []string{
		"Title: " + extractNixdevTitle(text, docname),
		"Source: " + nixdevBaseURL + "/" + docname + nixdevPageSuffix,
		"Docname: " + docname,
		"",
		strings.TrimRight(text, " \t\r\n"),
	}
	if truncated {
		lines = append(lines, "", truncatedMarker)
	}
	return strings.Join(lines, "\n"), nil
}
