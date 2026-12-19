package nixmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stubbedev/phix/internal/nixcmd"
)

const (
	flakeFile            = "flake.nix"
	inputPathSep         = ":"
	inputNestSep         = "."
	availableInputsShown = 10
	readFormatExample    = "nixpkgs:flake.nix"
)

var flakeArchiveArgs = []string{"flake", "archive", "--json"}

type flakeArchive struct {
	Path   string                  `json:"path"`
	Inputs map[string]flakeArchive `json:"inputs"`
}

func (s *Server) flakeInputs(ctx context.Context, dir string) (*flakeArchive, error) {
	if _, err := os.Stat(filepath.Join(dir, flakeFile)); err != nil {
		return nil, fail(codeFlakeError, fmt.Sprintf("Not a flake directory: %s (no %s found)", dir, flakeFile))
	}
	stdout, stderr, err := s.runner.Run(ctx, dir, nixcmd.Argv(flakeArchiveArgs...))
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, fail(codeNixNotFound, "Nix is not installed or not in PATH")
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fail(codeTimeout, "nix flake archive timed out")
	case err != nil:
		msg := strings.TrimSpace(string(stderr))
		switch {
		case strings.Contains(msg, "does not provide attribute"):
			return nil, fail(codeFlakeError, "Invalid flake: "+msg)
		default:
			return nil, fail(codeFlakeError, "Failed to get flake inputs: "+firstNonEmpty(msg, err.Error()))
		}
	}
	var data flakeArchive
	if err := json.Unmarshal(stdout, &data); err != nil {
		return nil, failWith(codeFlakeError, "Failed to parse flake archive output", err)
	}
	return &data, nil
}

func flattenInputs(data *flakeArchive, prefix string, into map[string]string) map[string]string {
	for name, info := range data.Inputs {
		full := name
		if prefix != "" {
			full = prefix + inputNestSep + name
		}
		if info.Path != "" {
			into[full] = info.Path
		}
		flattenInputs(&info, full, into)
	}
	return into
}

type inputPaths map[string]string

func (in inputPaths) lookup(name string) (string, error) {
	if path, ok := in[name]; ok {
		return path, nil
	}
	keys := slices.Sorted(maps.Keys(in))
	msg := strings.Join(keys[:min(len(keys), availableInputsShown)], ", ")
	if len(keys) > availableInputsShown {
		msg += fmt.Sprintf(" ... and %d more", len(keys)-availableInputsShown)
	}
	return "", fail(codeNotFound, fmt.Sprintf("Input '%s' not found. Available: %s", name, msg))
}

type flakeInputsCmd struct {
	dir   string
	op    flakeOp
	query string
	limit int
}

func (c flakeInputsCmd) run(ctx context.Context, s *Server, roots rootLister) (string, error) {
	dir := rootDir(ctx, roots, c.dir)
	switch c.op {
	case flakeLs:
		return s.flakeInputsLs(ctx, dir, c.query)
	case flakeRead:
		return s.flakeInputsRead(ctx, dir, c.query, c.limit)
	default:
		return s.flakeInputsList(ctx, dir)
	}
}

func (s *Server) resolvedInputs(ctx context.Context, dir string) (*flakeArchive, inputPaths, error) {
	data, err := s.flakeInputs(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	return data, flattenInputs(data, "", map[string]string{}), nil
}

func (s *Server) flakeInputsList(ctx context.Context, dir string) (string, error) {
	data, inputs, err := s.resolvedInputs(ctx, dir)
	if err != nil {
		return "", err
	}
	if len(inputs) == 0 {
		return "No inputs found for this flake.", nil
	}
	names := slices.Sorted(maps.Keys(inputs))
	lines := make([]string, 0, 3+3*len(names))
	lines = append(lines, fmt.Sprintf("Flake inputs (%d found):", len(inputs)), "Flake path: "+firstNonEmpty(data.Path, dir), "")
	for _, name := range names {
		lines = append(lines, "* "+name, "  "+inputs[name], "")
	}
	return joinTrimmed(lines), nil
}

func (s *Server) inputTarget(ctx context.Context, dir, input, sub string) (string, error) {
	_, inputs, err := s.resolvedInputs(ctx, dir)
	if err != nil {
		return "", err
	}
	storePath, err := inputs.lookup(input)
	if err != nil {
		return "", err
	}
	target := filepath.Join(storePath, sub)
	if !s.withinStore(target) {
		return "", s.outsideStore()
	}
	return target, nil
}

func (s *Server) flakeInputsLs(ctx context.Context, dir, query string) (string, error) {
	input, sub, _ := strings.Cut(query, inputPathSep)
	sub = strings.TrimLeft(sub, "/")
	target, err := s.inputTarget(ctx, dir, input, sub)
	if err != nil {
		return "", err
	}
	display := input
	if sub != "" {
		display = input + inputPathSep + sub
	}
	return listDirectory(target, display, lineLimit.max)
}

func (s *Server) flakeInputsRead(ctx context.Context, dir, query string, limit int) (string, error) {
	input, rawPath, ok := strings.Cut(query, inputPathSep)
	if !ok {
		return "", fail(codeInvalidFormat, "Read requires 'input:path' format (e.g., '"+readFormatExample+"')")
	}
	path := strings.TrimLeft(rawPath, "/")
	if path == "" {
		return "", fail(codeInvalidFormat, "File path required (e.g., '"+readFormatExample+"')")
	}
	target, err := s.inputTarget(ctx, dir, input, path)
	if err != nil {
		return "", err
	}
	return readTextFile(target, input+inputPathSep+path, limit)
}
