package nixcmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/stubbedev/phix/internal/proc"
)

const (
	VersionFlag    = "--version"
	jsonFlag       = "--json"
	jsonFormatFlag = "--json-format"
	jsonFormatV1   = "1"
	lixPrefix      = "Lix"
)

var jsonFormatSince = Version{Major: 2, Minor: 33}

type Version struct {
	Implementation string
	Major          int
	Minor          int
}

func ParseVersion(out string) (Version, error) {
	line, _, _ := strings.Cut(out, "\n")
	open := strings.IndexByte(line, '(')
	end := strings.LastIndexByte(line, ')')
	if open < 0 || end < open {
		return Version{}, fmt.Errorf("parsing nix version %q: no implementation in parentheses", line)
	}
	release := strings.TrimSpace(line[end+1:])
	majorText, rest, ok := strings.Cut(release, ".")
	if !ok {
		return Version{}, fmt.Errorf("parsing nix version %q: no minor version", line)
	}
	minorEnd := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
	if minorEnd < 0 {
		minorEnd = len(rest)
	}
	major, err := strconv.Atoi(majorText)
	if err != nil {
		return Version{}, fmt.Errorf("parsing nix version %q: %w", line, err)
	}
	minor, err := strconv.Atoi(rest[:minorEnd])
	if err != nil {
		return Version{}, fmt.Errorf("parsing nix version %q: %w", line, err)
	}
	return Version{Implementation: line[open+1 : end], Major: major, Minor: minor}, nil
}

func (v Version) atLeast(o Version) bool {
	return v.Major > o.Major || v.Major == o.Major && v.Minor >= o.Minor
}

func (v Version) hasJSONFormat() bool {
	return !strings.HasPrefix(v.Implementation, lixPrefix) && v.atLeast(jsonFormatSince)
}

type Nix struct {
	proc.Runner
	once    sync.Once
	version Version
	err     error
}

func New(r proc.Runner) *Nix {
	return &Nix{Runner: r}
}

func (n *Nix) Version(ctx context.Context) (Version, error) {
	n.once.Do(func() {
		out, err := proc.Output(ctx, proc.Quiet(n.Runner), proc.Cmd{Argv: []string{Program, VersionFlag}, Stdin: strings.NewReader("")})
		if err != nil {
			n.err = fmt.Errorf("querying the nix version: %w", err)
			return
		}
		n.version, n.err = ParseVersion(string(out))
	})
	return n.version, n.err
}

func (n *Nix) StoreInfoJSON(ctx context.Context) ([]string, error) {
	v, err := n.Version(ctx)
	if err != nil {
		return nil, err
	}
	if !v.hasJSONFormat() {
		return []string{jsonFlag}, nil
	}
	return []string{jsonFlag, jsonFormatFlag, jsonFormatV1}, nil
}
