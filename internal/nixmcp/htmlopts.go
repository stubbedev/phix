package nixmcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	darwinLabel       = "nix-darwin"
	darwinService     = "nix-darwin manual"
	optionTypeLabel   = "Type:"
	darwinInfoMatches = 5
	darwinBrowseShown = 100
	darwinTopShown    = 5
)

type htmlOption struct {
	name      string
	nameLower string
	desc      string
	typ       string
}

func (s *Server) loadDarwinOptions(ctx context.Context) ([]htmlOption, error) {
	var opts []htmlOption
	err := s.fetch(ctx, get(darwinURL, nil, plainHeader, pageTimeout), func(r io.Reader) error {
		var err error
		opts, err = parseHTMLOptions(r)
		return err
	})
	return opts, err
}

type optionParser struct {
	opts      []htmlOption
	text      strings.Builder
	name      string
	inDt      bool
	ddDepth   int
	inP       bool
	paragraph int
	current   htmlOption
}

func parseHTMLOptions(r io.Reader) ([]htmlOption, error) {
	z := html.NewTokenizer(r)
	var p optionParser
	for {
		switch z.Next() {
		case html.ErrorToken:
			if err := z.Err(); !errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("parsing the %s: %w", darwinService, err)
			}
			return slices.Clip(p.opts), nil
		case html.TextToken:
			if p.inDt || p.inP {
				p.text.Write(z.Text())
			}
		case html.StartTagToken:
			name, _ := z.TagName()
			p.start(atom.Lookup(name))
		case html.EndTagToken:
			name, _ := z.TagName()
			p.end(atom.Lookup(name))
		}
	}
}

func (p *optionParser) start(a atom.Atom) {
	switch {
	case a == atom.Dt && p.ddDepth == 0:
		p.closeParagraph()
		p.inDt = true
		p.text.Reset()
	case a == atom.Dd:
		if p.ddDepth == 0 {
			p.current = htmlOption{name: p.name}
			p.paragraph = 0
		}
		p.ddDepth++
	case a == atom.P && p.ddDepth > 0:
		p.closeParagraph()
		p.inP = true
		p.text.Reset()
	}
}

func (p *optionParser) end(a atom.Atom) {
	switch {
	case a == atom.Dt && p.inDt:
		p.inDt = false
		p.name = collapseSpace(p.text.String())
	case a == atom.P && p.inP:
		p.closeParagraph()
	case a == atom.Dd && p.ddDepth > 0:
		p.ddDepth--
		if p.ddDepth == 0 {
			p.closeParagraph()
			p.finishOption()
		}
	}
}

func (p *optionParser) closeParagraph() {
	if !p.inP {
		return
	}
	p.inP = false
	text := collapseSpace(p.text.String())
	if p.paragraph == 0 {
		p.current.desc = truncate(text, summaryWidth)
	}
	p.paragraph++
	if after, ok := strings.CutPrefix(text, optionTypeLabel); ok && p.current.typ == "" {
		p.current.typ = strings.TrimSpace(after)
	}
}

func (p *optionParser) finishOption() {
	name := p.current.name
	p.name = ""
	if name == "" || (!strings.Contains(name, ".") && strings.Contains(name, " ")) {
		return
	}
	p.current.nameLower = strings.ToLower(name)
	p.opts = append(p.opts, p.current)
}

func (s *Server) darwinOptions(ctx context.Context) ([]htmlOption, error) {
	opts, err := s.darwin.get(ctx)
	if err != nil {
		return nil, upstreamError(darwinService, err)
	}
	return opts, nil
}

func (s *Server) searchDarwin(ctx context.Context, c searchCmd) (string, error) {
	opts, err := s.darwinOptions(ctx)
	if err != nil {
		return "", err
	}
	ql := strings.ToLower(c.query)
	lines := []string{""}
	found := 0
	for i := range opts {
		opt := &opts[i]
		if !strings.Contains(opt.nameLower, ql) {
			continue
		}
		lines = append(lines, "* "+opt.name)
		if opt.typ != "" {
			lines = append(lines, "  Type: "+opt.typ)
		}
		if opt.desc != "" {
			lines = append(lines, "  "+opt.desc)
		}
		lines = append(lines, "")
		if found++; found == c.limit {
			break
		}
	}
	if found == 0 {
		return fmt.Sprintf("No %s options found matching '%s'", darwinLabel, c.query), nil
	}
	lines[0] = fmt.Sprintf("Found %d %s options matching '%s':\n", found, darwinLabel, c.query)
	return joinTrimmed(lines), nil
}

func (s *Server) infoDarwin(ctx context.Context, c infoCmd) (string, error) {
	opts, err := s.darwinOptions(ctx)
	if err != nil {
		return "", err
	}
	var similar []string
	for i := range opts {
		opt := &opts[i]
		if opt.name == c.query {
			info := []string{"Option: " + opt.name}
			if opt.typ != "" {
				info = append(info, "Type: "+opt.typ)
			}
			if opt.desc != "" {
				info = append(info, "Description: "+opt.desc)
			}
			return strings.Join(info, "\n"), nil
		}
		if len(similar) < darwinInfoMatches && strings.Contains(opt.name, c.query) {
			similar = append(similar, opt.name)
		}
	}
	if len(similar) > 0 {
		return "", fail(codeNotFound, fmt.Sprintf("Option '%s' not found. Similar: %s", c.query, strings.Join(similar, ", ")))
	}
	return "", fail(codeNotFound, fmt.Sprintf("Option '%s' not found", c.query))
}

func (s *Server) statsDarwin(ctx context.Context, _ statsCmd) (string, error) {
	opts, err := s.darwinOptions(ctx)
	if err != nil {
		return "", err
	}
	if len(opts) == 0 {
		return "", fail(codeError, fmt.Sprintf("Failed to fetch %s statistics", darwinLabel))
	}
	categories := map[string]int{}
	for i := range opts {
		cat, _, _ := strings.Cut(opts[i].name, ".")
		categories[cat]++
	}
	lines := []string{
		darwinLabel + " Statistics:",
		"* Total options: " + comma(len(opts)),
		"* Categories: " + strconv.Itoa(len(categories)),
		"* Top categories:",
	}
	for _, e := range topN(categories, darwinTopShown) {
		lines = append(lines, "  - "+e.key+": "+comma(e.val))
	}
	return strings.Join(lines, "\n"), nil
}

func (s *Server) browseDarwin(ctx context.Context, c browseCmd) (string, error) {
	opts, err := s.darwinOptions(ctx)
	if err != nil {
		return "", err
	}
	if c.prefix == "" {
		categories := map[string]int{}
		for i := range opts {
			if cat, _, ok := strings.Cut(opts[i].name, "."); ok && len(cat) > 1 && isIdentifier(cat) && cat == strings.ToLower(cat) {
				categories[cat]++
			}
		}
		lines := make([]string, 0, 1+len(categories))
		lines = append(lines, fmt.Sprintf("%s categories (%d total):\n", darwinLabel, len(categories)))
		for _, e := range topN(categories, len(categories)) {
			lines = append(lines, fmt.Sprintf("* %s (%d options)", e.key, e.val))
		}
		return strings.Join(lines, "\n"), nil
	}

	var matches []*htmlOption
	for i := range opts {
		if name := opts[i].name; name == c.prefix || strings.HasPrefix(name, c.prefix+".") {
			matches = append(matches, &opts[i])
			if len(matches) == darwinBrowseShown {
				break
			}
		}
	}
	if len(matches) == 0 {
		return fmt.Sprintf("No %s options found with prefix '%s'", darwinLabel, c.prefix), nil
	}
	slices.SortFunc(matches, func(a, b *htmlOption) int { return strings.Compare(a.name, b.name) })
	lines := make([]string, 0, 1+3*len(matches))
	lines = append(lines, fmt.Sprintf("%s options with prefix '%s' (%d found):\n", darwinLabel, c.prefix, len(matches)))
	for _, opt := range matches {
		lines = append(lines, "* "+opt.name)
		if opt.desc != "" {
			lines = append(lines, "  "+opt.desc)
		}
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func isIdentifier(s string) bool {
	for i, c := range s {
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 0 && c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return s != ""
}
