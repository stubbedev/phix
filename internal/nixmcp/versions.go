package nixmcp

import (
	"context"
	"fmt"
	"strings"
)

type versionsCmd struct {
	pkg     string
	version string
	limit   int
}

func (c versionsCmd) run(ctx context.Context, s *Server, _ rootLister) (string, error) {
	releases, err := s.fetchNixhubPkg(ctx, c.pkg)
	if err != nil {
		return "", err
	}
	if c.version != "" {
		return c.findVersion(releases), nil
	}

	latest := &releases[0]
	lines := []string{"Package: " + c.pkg}
	if latest.License != "" {
		lines = append(lines, "License: "+latest.License)
	}
	if latest.Homepage != "" {
		lines = append(lines, "Homepage: "+latest.Homepage)
	}
	if progs := latest.Systems.programs(); len(progs) > 0 {
		lines = append(lines, "Programs: "+formatProgramList(progs))
	}
	shown := releases[:min(len(releases), c.limit)]
	lines = append(lines,
		fmt.Sprintf("Total versions: %d", len(releases)),
		"",
		fmt.Sprintf("Recent versions (%d of %d):\n", len(shown), len(releases)),
	)
	for i := range shown {
		lines = append(lines, shown[i].format()...)
		lines = append(lines, "")
	}
	return joinTrimmed(lines), nil
}

func (c versionsCmd) findVersion(releases []nixhubRelease) string {
	for i := range releases {
		if releases[i].Version == c.version {
			lines := []string{fmt.Sprintf("Found %s version %s\n", c.pkg, c.version)}
			return strings.Join(append(lines, releases[i].commitLines("")...), "\n")
		}
	}
	avail := make([]string, 0, min(len(releases), c.limit))
	for _, r := range releases[:min(len(releases), c.limit)] {
		avail = append(avail, r.Version)
	}
	return fmt.Sprintf("Version %s not found for %s\nAvailable: %s", c.version, c.pkg, strings.Join(avail, ", "))
}
