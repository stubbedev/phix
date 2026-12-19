package nixmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	noogleService        = "Noogle"
	noogleDataKey        = "data"
	noogleBrowseShown    = 100
	noogleSimilarShown   = 5
	noogleExactScore     = 100
	noogleSuffixScore    = 50
	noogleAliasScore     = 40
	noogleSubstringScore = 30
	noogleDescScore      = 10
)

type noogleLocation struct {
	File string `json:"file"`
	Line *int   `json:"line"`
}

type noogleDoc struct {
	Meta struct {
		Title      string     `json:"title"`
		Path       []string   `json:"path"`
		Aliases    [][]string `json:"aliases"`
		Signature  string     `json:"signature"`
		PrimopMeta *struct {
			Arity *int     `json:"arity"`
			Args  []string `json:"args"`
		} `json:"primop_meta"`
		LambdaPosition *noogleLocation `json:"lambda_position"`
		AttrPosition   *noogleLocation `json:"attr_position"`
	} `json:"meta"`
	Content *struct {
		Content string `json:"content"`
	} `json:"content"`
}

type noogleFunction struct {
	path         string
	pathLower    string
	signature    string
	description  string
	descLower    string
	aliases      []string
	aliasesLower []string
	primop       string
	source       string
}

func (d *noogleDoc) function() noogleFunction {
	f := noogleFunction{path: d.Meta.Title, signature: strings.TrimSpace(d.Meta.Signature)}
	if len(d.Meta.Path) > 0 {
		f.path = strings.Join(d.Meta.Path, ".")
	}
	f.pathLower = strings.ToLower(f.path)
	if d.Content != nil {
		f.description = stripHTML(d.Content.Content)
		f.descLower = strings.ToLower(f.description)
	}
	if n := len(d.Meta.Aliases); n > 0 {
		f.aliases = make([]string, n)
		f.aliasesLower = make([]string, n)
		for i, a := range d.Meta.Aliases {
			f.aliases[i] = strings.Join(a, ".")
			f.aliasesLower[i] = strings.ToLower(f.aliases[i])
		}
	}
	if p := d.Meta.PrimopMeta; p != nil && p.Arity != nil {
		f.primop = "Primop: Yes (arity: " + strconv.Itoa(*p.Arity)
		if len(p.Args) > 0 {
			f.primop += ", args: " + strings.Join(p.Args, ", ")
		}
		f.primop += ")"
	}
	if pos := firstNonNil(d.Meta.LambdaPosition, d.Meta.AttrPosition); pos != nil && pos.File != "" {
		f.source = "Source: " + pos.File
		if pos.Line != nil {
			f.source += ":" + strconv.Itoa(*pos.Line)
		}
	}
	return f
}

func firstNonNil[T any](ptrs ...*T) *T {
	for _, p := range ptrs {
		if p != nil {
			return p
		}
	}
	return nil
}

func (f *noogleFunction) category() string {
	first, rest, ok := strings.Cut(f.path, ".")
	if !ok {
		return f.path
	}
	second, _, _ := strings.Cut(rest, ".")
	return first + "." + second
}

func (s *Server) loadNoogle(ctx context.Context) ([]noogleFunction, error) {
	var fns []noogleFunction
	err := s.fetch(ctx, get(noogleAPI, nil, plainHeader, bulkTimeout), func(r io.Reader) error {
		var err error
		fns, err = decodeNoogle(r)
		return err
	})
	return fns, err
}

func decodeNoogle(r io.Reader) ([]noogleFunction, error) {
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return nil, err
	}
	var fns []noogleFunction
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("reading the Noogle data: %w", err)
		}
		if key != noogleDataKey {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, fmt.Errorf("reading the Noogle data: %w", err)
			}
			continue
		}
		if fns, err = decodeNoogleFunctions(dec); err != nil {
			return nil, err
		}
	}
	if fns == nil {
		return nil, errors.New("reading the Noogle data: no " + noogleDataKey + " array")
	}
	return fns, nil
}

func decodeNoogleFunctions(dec *json.Decoder) ([]noogleFunction, error) {
	if err := expectDelim(dec, '['); err != nil {
		return nil, err
	}
	fns := make([]noogleFunction, 0, 4096)
	for dec.More() {
		var doc noogleDoc
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("decoding Noogle function %d: %w", len(fns), err)
		}
		fns = append(fns, doc.function())
	}
	return slices.Clip(fns), expectDelim(dec, ']')
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("reading the Noogle data: %w", err)
	}
	if tok != want {
		return fmt.Errorf("reading the Noogle data: got %v, want %v", tok, want)
	}
	return nil
}

func (f *noogleFunction) score(ql string) int {
	switch {
	case f.pathLower == ql:
		return noogleExactScore
	case strings.HasSuffix(f.pathLower, ql):
		return noogleSuffixScore
	case strings.Contains(f.pathLower, ql):
		return noogleSubstringScore
	case slices.ContainsFunc(f.aliasesLower, func(a string) bool { return strings.Contains(a, ql) }):
		return noogleAliasScore
	case strings.Contains(f.descLower, ql):
		return noogleDescScore
	default:
		return 0
	}
}

func (s *Server) noogleData(ctx context.Context) ([]noogleFunction, error) {
	fns, err := s.noogle.get(ctx)
	if err != nil {
		return nil, upstreamError(noogleService, err)
	}
	return fns, nil
}

func (s *Server) searchNoogle(ctx context.Context, c searchCmd) (string, error) {
	fns, err := s.noogleData(ctx)
	if err != nil {
		return "", err
	}
	ql := strings.ToLower(c.query)
	type scored struct {
		score int
		fn    *noogleFunction
	}
	var matches []scored
	for i := range fns {
		if sc := fns[i].score(ql); sc > 0 {
			matches = append(matches, scored{sc, &fns[i]})
		}
	}
	if len(matches) == 0 {
		return fmt.Sprintf("No Noogle functions found matching '%s'", c.query), nil
	}
	slices.SortStableFunc(matches, func(a, b scored) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.fn.path, b.fn.path)
	})
	matches = matches[:min(len(matches), c.limit)]

	lines := make([]string, 0, 1+5*len(matches))
	lines = append(lines, fmt.Sprintf("Found %d Noogle functions matching '%s':\n", len(matches), c.query))
	for _, m := range matches {
		lines = append(lines, "* "+m.fn.path)
		if m.fn.signature != "" {
			lines = append(lines, "  Type: "+truncate(m.fn.signature, 100))
		}
		if m.fn.description != "" {
			lines = append(lines, "  "+truncate(m.fn.description, summaryWidth))
		}
		if len(m.fn.aliases) > 0 {
			lines = append(lines, "  Aliases: "+strings.Join(m.fn.aliases[:min(len(m.fn.aliases), 3)], ", "))
		}
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) infoNoogle(ctx context.Context, c infoCmd) (string, error) {
	fns, err := s.noogleData(ctx)
	if err != nil {
		return "", err
	}
	nl := strings.ToLower(c.query)
	var aliased *noogleFunction
	var similar []string
	for i := range fns {
		f := &fns[i]
		switch {
		case f.pathLower == nl:
			return f.format(), nil
		case aliased == nil && slices.Contains(f.aliasesLower, nl):
			aliased = f
		case strings.Contains(f.pathLower, nl) && len(similar) < noogleSimilarShown:
			similar = append(similar, f.path)
		}
	}
	if aliased != nil {
		return aliased.format(), nil
	}
	if len(similar) == 0 {
		return "", fail(codeNotFound, fmt.Sprintf("Noogle function '%s' not found", c.query))
	}
	return "", fail(codeNotFound, fmt.Sprintf("Function '%s' not found. Similar: %s", c.query, strings.Join(similar, ", ")))
}

func (f *noogleFunction) format() string {
	lines := []string{"Noogle Function: " + f.path}
	if f.signature != "" {
		lines = append(lines, "Type: "+f.signature)
	}
	lines = append(lines, "Path: "+f.path)
	if len(f.aliases) > 0 {
		lines = append(lines, "Aliases: "+strings.Join(f.aliases, ", "))
	}
	if f.primop != "" {
		lines = append(lines, f.primop)
	}
	lines = append(lines, "")
	if f.description != "" {
		lines = append(lines, "Description:", f.description, "")
	}
	if f.source != "" {
		lines = append(lines, f.source)
	}
	return joinTrimmed(lines)
}

func noogleCategories(fns []noogleFunction) map[string]int {
	categories := map[string]int{}
	for i := range fns {
		categories[fns[i].category()]++
	}
	return categories
}

func (s *Server) statsNoogle(ctx context.Context, _ statsCmd) (string, error) {
	fns, err := s.noogleData(ctx)
	if err != nil {
		return "", err
	}
	withSignatures, withDocs := 0, 0
	for i := range fns {
		if fns[i].signature != "" {
			withSignatures++
		}
		if fns[i].description != "" {
			withDocs++
		}
	}
	categories := noogleCategories(fns)
	lines := []string{
		"Noogle Statistics:",
		"* Total functions: " + comma(len(fns)),
		"* With type signatures: " + comma(withSignatures),
		"* With documentation: " + comma(withDocs),
		"* Categories: " + strconv.Itoa(len(categories)),
		"* Top categories:",
	}
	for _, e := range topN(categories, 10) {
		lines = append(lines, "  - "+e.key+": "+strconv.Itoa(e.val))
	}
	lines = append(lines, "", "Data source: noogle.dev (updated daily)")
	return strings.Join(lines, "\n"), nil
}

func (s *Server) browseNoogle(ctx context.Context, c browseCmd) (string, error) {
	fns, err := s.noogleData(ctx)
	if err != nil {
		return "", err
	}
	if c.prefix == "" {
		categories := noogleCategories(fns)
		lines := make([]string, 0, 1+len(categories))
		lines = append(lines, fmt.Sprintf("Noogle function categories (%d total):\n", len(categories)))
		for _, e := range topN(categories, len(categories)) {
			lines = append(lines, fmt.Sprintf("* %s (%d functions)", e.key, e.val))
		}
		return strings.Join(lines, "\n"), nil
	}

	pl := strings.ToLower(c.prefix)
	prefixDot := strings.TrimSuffix(pl, ".") + "."
	var matches []*noogleFunction
	for i := range fns {
		if p := fns[i].pathLower; p == pl || strings.HasPrefix(p, prefixDot) {
			matches = append(matches, &fns[i])
		}
	}
	if len(matches) == 0 {
		return fmt.Sprintf("No Noogle functions found with prefix '%s'", c.prefix), nil
	}
	slices.SortFunc(matches, func(a, b *noogleFunction) int { return strings.Compare(a.path, b.path) })
	shown := matches[:min(len(matches), noogleBrowseShown)]
	lines := make([]string, 0, 2+4*len(shown))
	lines = append(lines, fmt.Sprintf("Noogle functions with prefix '%s' (%d found):\n", c.prefix, len(matches)))
	for _, f := range shown {
		lines = append(lines, "* "+f.path)
		if f.signature != "" {
			lines = append(lines, "  Type: "+truncate(f.signature, 80))
		}
		if f.description != "" {
			lines = append(lines, "  "+truncate(f.description, 150))
		}
		lines = append(lines, "")
	}
	if len(matches) > noogleBrowseShown {
		lines = append(lines, fmt.Sprintf("... and %d more functions", len(matches)-noogleBrowseShown))
	}
	return joinTrimmed(lines), nil
}
