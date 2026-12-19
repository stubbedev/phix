package nixmcp

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
)

const (
	nixosSearchService = "NixOS search"
	homeManagerLabel   = "Home Manager options"
	renderedHTMLOpen   = "<rendered-html>"
	renderedHTMLClose  = "</rendered-html>"
)

func cleanOptionDesc(desc string) string {
	if !strings.Contains(desc, renderedHTMLOpen) {
		return desc
	}
	desc = strings.ReplaceAll(desc, renderedHTMLOpen, "")
	desc = strings.ReplaceAll(desc, renderedHTMLClose, "")
	return strings.TrimSpace(stripTags(desc))
}

func stripTags(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for {
		open := strings.IndexByte(s, '<')
		if open < 0 {
			break
		}
		end := strings.IndexByte(s[open:], '>')
		if end < 0 {
			break
		}
		b.WriteString(s[:open])
		s = s[open+end+1:]
	}
	b.WriteString(s)
	return b.String()
}

func packageQuery(query string) esClause {
	pname := query
	if _, after, ok := strings.CutLast(query, "."); ok {
		pname = after
	}
	return esBool{
		Must: []esClause{esTypeIs(docTypePackage)},
		Should: []esClause{
			esMatchBoost(fieldPackagePname, pname, 3),
			esMatchBoost(fieldPackageAttrName, query, 2),
			esMatch(fieldPackageDescription, pname),
		},
		MinimumShouldMatch: 1,
	}.clause()
}

func programQuery(query string) esClause {
	return esBool{
		Must: []esClause{esTypeIs(docTypePackage)},
		Should: []esClause{
			esMatchBoost(fieldPackagePrograms, query, 2),
			esMatch(fieldPackagePname, query),
		},
		MinimumShouldMatch: 1,
	}.clause()
}

func optionQuery(query, optionType string) esClause {
	return esBool{
		Must: []esClause{esTypeIs(optionType)},
		Should: []esClause{
			esWildcard(fieldOptionName, "*"+query+"*"),
			esMatch(fieldOptionDescription, query),
		},
		MinimumShouldMatch: 1,
	}.clause()
}

func exactQuery(docType, field, value string) esClause {
	return esBool{Must: []esClause{esTypeIs(docType), esTerm(field, value)}}.clause()
}

func (s *Server) searchNixOS(ctx context.Context, c searchCmd) (string, error) {
	switch c.kind {
	case searchFlakes:
		return s.searchFlakes(ctx, c)
	case searchOptions:
		return s.searchOptions(ctx, c, searchOptions.String(), docTypeOption)
	case searchPrograms:
		return s.searchPackages(ctx, c, programQuery(c.query), formatProgramHit)
	default:
		return s.searchPackages(ctx, c, packageQuery(c.query), formatPackageHit)
	}
}

func formatPackageHit(lines []string, src *esSource, _ string) []string {
	display := src.PackagePname
	if src.PackageAttrName != "" && src.PackageAttrName != src.PackagePname {
		display = src.PackageAttrName
	}
	lines = append(lines, "* "+display+" ("+src.PackagePversion+")")
	if src.PackageDescription != "" {
		lines = append(lines, "  "+src.PackageDescription)
	}
	return append(lines, "")
}

func formatProgramHit(lines []string, src *esSource, query string) []string {
	for _, prog := range src.PackagePrograms {
		if strings.EqualFold(prog, query) {
			lines = append(lines, "* "+prog+" (provided by "+src.PackagePname+")", "")
		}
	}
	return lines
}

func (s *Server) searchPackages(
	ctx context.Context,
	c searchCmd,
	query esClause,
	format func([]string, *esSource, string) []string,
) (string, error) {
	index, err := s.channelIndex(ctx, c.channel)
	if err != nil {
		return "", err
	}
	hits, err := s.esQuery(ctx, index, query, c.limit)
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No %s found matching '%s'", c.kind, c.query), nil
	}
	lines := make([]string, 0, 1+3*len(hits))
	lines = append(lines, fmt.Sprintf("Found %d %s matching '%s':\n", len(hits), c.kind, c.query))
	for i := range hits {
		lines = format(lines, &hits[i].Source, c.query)
	}
	return joinTrimmed(lines), nil
}

func (s *Server) searchHomeManager(ctx context.Context, c searchCmd) (string, error) {
	return s.searchOptions(ctx, c, homeManagerLabel, docTypeHomeManagerOption)
}

func (s *Server) searchOptions(ctx context.Context, c searchCmd, label, optionType string) (string, error) {
	index, err := s.channelIndex(ctx, c.channel)
	if err != nil {
		return "", err
	}
	hits, err := s.esQuery(ctx, index, optionQuery(c.query, optionType), c.limit)
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No %s found matching '%s'", label, c.query), nil
	}
	lines := make([]string, 0, 1+4*len(hits))
	lines = append(lines, fmt.Sprintf("Found %d %s matching '%s':\n", len(hits), label, c.query))
	for i := range hits {
		src := &hits[i].Source
		lines = append(lines, "* "+src.OptionName)
		if src.OptionType != "" {
			lines = append(lines, "  Type: "+src.OptionType)
		}
		if desc := cleanOptionDesc(src.OptionDescription); desc != "" {
			lines = append(lines, "  "+desc)
		}
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) infoNixOS(ctx context.Context, c infoCmd) (string, error) {
	index, err := s.channelIndex(ctx, c.channel)
	if err != nil {
		return "", err
	}
	if c.kind == infoPackage {
		return s.infoPackage(ctx, index, c)
	}
	return s.infoOption(ctx, index, c.query, docTypeOption)
}

func (s *Server) infoPackage(ctx context.Context, index string, c infoCmd) (string, error) {
	hits, err := s.esQuery(ctx, index, exactQuery(docTypePackage, fieldPackageAttrName, c.query), 1)
	if err != nil {
		return "", err
	}
	var candidates []esHit
	if len(hits) == 0 {
		candidates, err = s.esQuery(ctx, index, exactQuery(docTypePackage, fieldPackagePname, c.query), 5)
		if err != nil {
			return "", err
		}
		if len(candidates) == 0 {
			return "", fail(codeNotFound, fmt.Sprintf("Package '%s' not found", c.query))
		}
		hits = []esHit{selectPackageHit(candidates)}
	}

	src := &hits[0].Source
	info := []string{"Package: " + src.PackagePname}
	if src.PackageAttrName != "" && src.PackageAttrName != src.PackagePname {
		info = append(info, "Attribute: "+src.PackageAttrName)
	}
	info = append(info, "Version: "+src.PackagePversion)
	if src.PackageDescription != "" {
		info = append(info, "Description: "+src.PackageDescription)
	}
	if len(src.PackageHomepage) > 0 {
		info = append(info, "Homepage: "+src.PackageHomepage[0])
	}
	if len(src.PackageLicenseSet) > 0 {
		info = append(info, "License: "+strings.Join(src.PackageLicenseSet, ", "))
	}
	if len(candidates) > 1 {
		if note := pnameDisambiguation(c, src, candidates); note != "" {
			info = append(info, "", note)
		}
	}
	return strings.Join(info, "\n"), nil
}

func isCanonical(src *esSource) bool { return src.PackageAttrName == src.PackagePname }

func selectPackageHit(candidates []esHit) esHit {
	for _, h := range candidates {
		if isCanonical(&h.Source) {
			return h
		}
	}
	return slices.MinFunc(candidates, func(a, b esHit) int {
		return cmp.Or(
			strings.Compare(a.Source.PackageAttrName, b.Source.PackageAttrName),
			strings.Compare(a.Source.PackagePname, b.Source.PackagePname),
		)
	})
}

func pnameDisambiguation(c infoCmd, chosen *esSource, candidates []esHit) string {
	chosenAttr := firstNonEmpty(chosen.PackageAttrName, chosen.PackagePname)
	others := make([]string, 0, len(candidates))
	pickedCanonical := false
	for i := range candidates {
		h := &candidates[i].Source
		if a := h.PackageAttrName; a != "" && a != chosenAttr && !slices.Contains(others, a) {
			others = append(others, a)
		}
		pickedCanonical = pickedCanonical || (isCanonical(h) && h.PackagePname == c.query)
	}
	if len(others) == 0 {
		return ""
	}
	slices.Sort(others)
	chosenLabel := "a representative entry"
	if pickedCanonical {
		chosenLabel = "the canonical entry"
	}
	retry := fmt.Sprintf(`{"action": "info", "query": %q, "channel": %q}`, others[0], c.channel)
	return fmt.Sprintf(
		"Note: '%s' is a pname shared by multiple packages. Returned %s (%s). "+
			"Other attributes with the same pname: %s. Pass an exact attribute to disambiguate, e.g. %s.",
		c.query, chosenLabel, chosenAttr, strings.Join(others, ", "), retry)
}

func (s *Server) infoHomeManager(ctx context.Context, c infoCmd) (string, error) {
	index, err := s.channelIndex(ctx, c.channel)
	if err != nil {
		return "", err
	}
	return s.infoOption(ctx, index, c.query, docTypeHomeManagerOption)
}

func (s *Server) infoOption(ctx context.Context, index, name, optionType string) (string, error) {
	hits, err := s.esQuery(ctx, index, exactQuery(optionType, fieldOptionName, name), 1)
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return "", fail(codeNotFound, fmt.Sprintf("Option '%s' not found", name))
	}
	src := &hits[0].Source
	info := []string{"Option: " + src.OptionName}
	if src.OptionType != "" {
		info = append(info, "Type: "+src.OptionType)
	}
	if desc := cleanOptionDesc(src.OptionDescription); desc != "" {
		info = append(info, "Description: "+desc)
	}
	if src.OptionDefault != "" {
		info = append(info, "Default: "+src.OptionDefault)
	}
	if src.OptionExample != "" {
		info = append(info, "Example: "+src.OptionExample)
	}
	return strings.Join(info, "\n"), nil
}

func (s *Server) statsHomeManager(ctx context.Context, c statsCmd) (string, error) {
	index, err := s.channelIndex(ctx, c.channel)
	if err != nil {
		return "", err
	}
	count, err := s.esCount(ctx, index, esTypeIs(docTypeHomeManagerOption))
	if err != nil {
		return "", upstreamError(nixosSearchService, err)
	}
	if count == 0 {
		return "", fail(codeError, "Failed to retrieve Home Manager statistics")
	}
	return fmt.Sprintf("Home Manager Statistics (%s):\n* Options: %s", c.channel, comma(count)), nil
}

func (s *Server) statsNixOS(ctx context.Context, c statsCmd) (string, error) {
	index, err := s.channelIndex(ctx, c.channel)
	if err != nil {
		return "", err
	}
	var pkgCount, optCount int64
	var pkgErr, optErr error
	var wg sync.WaitGroup
	wg.Go(func() { pkgCount, pkgErr = s.esCount(ctx, index, esTypeIs(docTypePackage)) })
	wg.Go(func() { optCount, optErr = s.esCount(ctx, index, esTypeIs(docTypeOption)) })
	wg.Wait()
	if err := cmp.Or(pkgErr, optErr); err != nil {
		return "", upstreamError(nixosSearchService, err)
	}
	if pkgCount == 0 && optCount == 0 {
		return "", fail(codeError, "Failed to retrieve statistics")
	}
	return fmt.Sprintf("NixOS Statistics (%s):\n* Packages: %s\n* Options: %s", c.channel, comma(pkgCount), comma(optCount)), nil
}

func joinTrimmed(lines []string) string { return strings.TrimSpace(strings.Join(lines, "\n")) }
