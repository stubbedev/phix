package closure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/stubbedev/phix/internal/nixcmd"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/storepath"
	"github.com/stubbedev/phix/internal/ui"
)

const systemPathSuffix = "-system-path"

type Closure struct {
	Sizes    map[string]int64
	Selected map[string]bool
}

type pathInfo struct {
	NarSize     int64    `json:"narSize"`
	ClosureSize int64    `json:"closureSize"`
	References  []string `json:"references"`
}

func pathInfoJSON(ctx context.Context, r proc.Runner, flags []string, paths ...string) ([]byte, error) {
	argv := append(nixcmd.Argv("path-info", "--json"), flags...)
	return proc.Output(ctx, proc.Quiet(r), proc.Cmd{Argv: append(argv, paths...), Stdin: strings.NewReader("")})
}

func Load(ctx context.Context, r proc.Runner, root string) (Closure, error) {
	out, err := pathInfoJSON(ctx, r, []string{"--recursive"}, root)
	if err != nil {
		return Closure{}, fmt.Errorf("querying the closure of %s: %w", root, err)
	}
	return Parse(root, out)
}

func ClosureSizes(ctx context.Context, r proc.Runner, paths []string) (map[string]int64, error) {
	if len(paths) == 0 {
		return map[string]int64{}, nil
	}
	out, err := pathInfoJSON(ctx, r, []string{"--closure-size"}, paths...)
	if err != nil {
		return nil, fmt.Errorf("querying closure sizes: %w", err)
	}
	var infos map[string]pathInfo
	if err := json.Unmarshal(out, &infos); err != nil {
		return nil, fmt.Errorf("decoding closure sizes: %w", err)
	}
	sizes := make(map[string]int64, len(paths))
	for _, p := range paths {
		info, ok := infos[p]
		if !ok {
			return nil, fmt.Errorf("querying closure sizes: nix reported nothing for %s", p)
		}
		sizes[p] = info.ClosureSize
	}
	return sizes, nil
}

func WriteHeader(w io.Writer, st ui.Style, oldPath, newPath string) {
	fmt.Fprintf(w, "%s %s\n%s %s\n\n", st.Paint("<<<", ui.Bold, ui.Red), oldPath, st.Paint(">>>", ui.Bold, ui.Green), newPath)
}

func Compare(ctx context.Context, r proc.Runner, w io.Writer, st ui.Style, oldPath, newPath string, opts RenderOptions) error {
	paths := []string{oldPath, newPath}
	closures := make([]Closure, len(paths))
	errs := make([]error, len(paths))
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Go(func() { closures[i], errs[i] = Load(ctx, r, p) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("comparing closures: %w", err)
	}
	return Render(w, st, Diff(closures[0], closures[1]), opts)
}

func Parse(root string, pathInfoJSON []byte) (Closure, error) {
	var infos map[string]pathInfo
	if err := json.Unmarshal(pathInfoJSON, &infos); err != nil {
		return Closure{}, fmt.Errorf("decoding the closure of %s: %w", root, err)
	}
	c := Closure{Sizes: make(map[string]int64, len(infos)), Selected: make(map[string]bool)}
	referenced := make(map[string]bool, len(infos))
	for path, info := range infos {
		if !storepath.Valid(path) {
			return Closure{}, fmt.Errorf("decoding the closure of %s: %q is not a store path", root, path)
		}
		c.Sizes[path] = info.NarSize
		for _, ref := range info.References {
			if ref != path {
				referenced[ref] = true
			}
		}
	}
	top, err := closureRoot(infos, referenced)
	if err != nil {
		return Closure{}, fmt.Errorf("decoding the closure of %s: %w", root, err)
	}
	for _, ref := range infos[top].References {
		if !strings.HasSuffix(ref, systemPathSuffix) {
			continue
		}
		for _, pkg := range infos[ref].References {
			c.Selected[storepath.Package(pkg)] = true
		}
	}
	return c, nil
}

func closureRoot(infos map[string]pathInfo, referenced map[string]bool) (string, error) {
	var roots []string
	for path := range infos {
		if !referenced[path] {
			roots = append(roots, path)
		}
	}
	if len(roots) != 1 {
		slices.Sort(roots)
		return "", fmt.Errorf("found %d paths no other path refers to (%s), want exactly the root", len(roots), strings.Join(roots, ", "))
	}
	return roots[0], nil
}
