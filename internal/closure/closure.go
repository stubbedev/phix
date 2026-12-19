package closure

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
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

const (
	systemPathSuffix = "-system-path"
	narSizeField     = "narSize"
	referencesField  = "references"
)

type Source struct {
	Path  string
	Store string
}

func (s Source) String() string {
	if s.Store == "" {
		return s.Path
	}
	return s.Path + " on " + s.Store
}

func (s Source) flags() []string {
	if s.Store == "" {
		return nil
	}
	return []string{"--store", s.Store}
}

type Closure struct {
	Sizes    map[string]int64
	Selected map[string]bool
}

type Nix interface {
	proc.Runner
	StoreInfoJSON(ctx context.Context) ([]string, error)
}

func queryPathInfo(ctx context.Context, nix Nix, flags []string, paths []string, decode func(io.Reader) error) error {
	jsonFlags, err := nix.StoreInfoJSON(ctx)
	if err != nil {
		return err
	}
	argv := append(nixcmd.Argv("path-info"), jsonFlags...)
	argv = append(append(argv, flags...), paths...)
	return proc.Stream(ctx, proc.Quiet(nix), proc.Cmd{Argv: argv, Stdin: strings.NewReader("")}, decode)
}

func Load(ctx context.Context, nix Nix, root Source) (Closure, error) {
	var c Closure
	err := queryPathInfo(ctx, nix, append(root.flags(), "--recursive"), []string{root.Path}, func(in io.Reader) error {
		var err error
		c, err = decodeClosure(in)
		return err
	})
	if err != nil {
		return Closure{}, fmt.Errorf("querying the closure of %s: %w", root, err)
	}
	return c, nil
}

func ClosureSizes(ctx context.Context, nix Nix, paths []string) (map[string]int64, error) {
	if len(paths) == 0 {
		return map[string]int64{}, nil
	}
	var infos map[string]struct {
		ClosureSize int64 `json:"closureSize"`
	}
	err := queryPathInfo(ctx, nix, []string{"--closure-size"}, paths, func(in io.Reader) error {
		return jsonv2.UnmarshalRead(in, &infos)
	})
	if err != nil {
		return nil, fmt.Errorf("querying closure sizes: %w", err)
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

func Compare(ctx context.Context, nix Nix, w io.Writer, st ui.Style, oldPath, newPath Source, opts RenderOptions) error {
	paths := []Source{oldPath, newPath}
	closures := make([]Closure, len(paths))
	errs := make([]error, len(paths))
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Go(func() { closures[i], errs[i] = Load(ctx, nix, p) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("comparing closures: %w", err)
	}
	return Render(w, st, Diff(closures[0], closures[1]), opts)
}

type pathID int

type closureDecoder struct {
	dec         *jsontext.Decoder
	ids         map[string]pathID
	paths       []string
	sizes       []int64
	seen        []bool
	referenced  []bool
	systemPaths map[pathID][]pathID
	packages    map[pathID][]pathID
	scratch     []byte
}

func decodeClosure(in io.Reader) (Closure, error) {
	d := closureDecoder{
		dec:         jsontext.NewDecoder(in),
		ids:         make(map[string]pathID),
		systemPaths: make(map[pathID][]pathID),
		packages:    make(map[pathID][]pathID),
	}
	if err := d.decode(); err != nil {
		return Closure{}, err
	}
	return d.closure()
}

func (d *closureDecoder) decode() error {
	if err := d.expect(jsontext.BeginObject.Kind()); err != nil {
		return err
	}
	for d.dec.PeekKind() != jsontext.EndObject.Kind() {
		path, err := d.storePath()
		if err != nil {
			return err
		}
		d.seen[path] = true
		if err := d.info(path); err != nil {
			return fmt.Errorf("%s: %w", d.paths[path], err)
		}
	}
	if err := d.expect(jsontext.EndObject.Kind()); err != nil {
		return err
	}
	if _, err := d.dec.ReadToken(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("trailing data after the path info object: %w", err)
	}
	return nil
}

func (d *closureDecoder) expect(kind jsontext.Kind) error {
	tok, err := d.dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != kind {
		return fmt.Errorf("found %v at offset %d, want %v", tok.Kind(), d.dec.InputOffset(), kind)
	}
	return nil
}

func (d *closureDecoder) info(path pathID) error {
	if err := d.expect(jsontext.BeginObject.Kind()); err != nil {
		return err
	}
	for d.dec.PeekKind() != jsontext.EndObject.Kind() {
		name, err := d.dec.ReadValue()
		if err != nil {
			return err
		}
		switch string(name) {
		case `"` + narSizeField + `"`:
			tok, err := d.dec.ReadToken()
			if err != nil {
				return err
			}
			if tok.Kind() != '0' {
				return fmt.Errorf("%s is %v, want a number", narSizeField, tok.Kind())
			}
			if d.sizes[path], err = tok.Int(); err != nil {
				return fmt.Errorf("%s: %w", narSizeField, err)
			}
		case `"` + referencesField + `"`:
			if err := d.references(path); err != nil {
				return fmt.Errorf("%s: %w", referencesField, err)
			}
		default:
			if err := d.dec.SkipValue(); err != nil {
				return err
			}
		}
	}
	return d.expect(jsontext.EndObject.Kind())
}

func (d *closureDecoder) references(path pathID) error {
	if err := d.expect(jsontext.BeginArray.Kind()); err != nil {
		return err
	}
	pkg := strings.HasSuffix(d.paths[path], systemPathSuffix)
	for d.dec.PeekKind() != jsontext.EndArray.Kind() {
		ref, err := d.storePath()
		if err != nil {
			return err
		}
		if ref == path {
			continue
		}
		d.referenced[ref] = true
		if strings.HasSuffix(d.paths[ref], systemPathSuffix) {
			d.systemPaths[path] = append(d.systemPaths[path], ref)
		}
		if pkg {
			d.packages[path] = append(d.packages[path], ref)
		}
	}
	return d.expect(jsontext.EndArray.Kind())
}

func (d *closureDecoder) storePath() (pathID, error) {
	v, err := d.dec.ReadValue()
	if err != nil {
		return 0, err
	}
	if v.Kind() != '"' {
		return 0, fmt.Errorf("found %v, want a store path string", v.Kind())
	}
	raw := []byte(v[1 : len(v)-1])
	if bytes.IndexByte(raw, '\\') >= 0 {
		if d.scratch, err = jsontext.AppendUnquote(d.scratch[:0], v); err != nil {
			return 0, err
		}
		raw = d.scratch
	}
	if id, ok := d.ids[string(raw)]; ok {
		return id, nil
	}
	path := string(raw)
	if !storepath.Valid(path) {
		return 0, fmt.Errorf("%q is not a store path", path)
	}
	id := pathID(len(d.paths))
	d.ids[path] = id
	d.paths = append(d.paths, path)
	d.sizes = append(d.sizes, 0)
	d.seen = append(d.seen, false)
	d.referenced = append(d.referenced, false)
	return id, nil
}

func (d *closureDecoder) closure() (Closure, error) {
	var roots []string
	root := pathID(-1)
	c := Closure{Sizes: make(map[string]int64, len(d.paths)), Selected: make(map[string]bool)}
	for id, path := range d.paths {
		if !d.seen[id] {
			return Closure{}, fmt.Errorf("%s is referenced but not listed", path)
		}
		c.Sizes[path] = d.sizes[id]
		if !d.referenced[id] {
			root = pathID(id)
			roots = append(roots, path)
		}
	}
	if len(roots) != 1 {
		slices.Sort(roots)
		return Closure{}, fmt.Errorf("found %d paths no other path refers to (%s), want exactly the root", len(roots), strings.Join(roots, ", "))
	}
	for _, systemPath := range d.systemPaths[root] {
		for _, pkg := range d.packages[systemPath] {
			c.Selected[storepath.Package(d.paths[pkg])] = true
		}
	}
	return c, nil
}
