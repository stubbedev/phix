package unit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	defaultTarget = "default.target"
	basicTarget   = "basic.target"
	socketsTarget = "sockets.target"
	timersTarget  = "timers.target"
	pathsTarget   = "paths.target"

	wantsSuffix    = ".wants"
	requiresSuffix = ".requires"
	dropInSuffix   = ".d"
	ConfSuffix     = ".conf"
)

var builtinTargets = map[string]Deps{
	defaultTarget: {Requires: mustNames(basicTarget), After: mustNames(basicTarget)},
	basicTarget: {
		Wants: mustNames(socketsTarget, timersTarget, pathsTarget),
		After: mustNames(socketsTarget, timersTarget, pathsTarget),
	},
	socketsTarget:                   {},
	timersTarget:                    {},
	pathsTarget:                     {},
	"shutdown.target":               {},
	"exit.target":                   {},
	"graphical-session.target":      {},
	"graphical-session-pre.target":  {},
	"xdg-desktop-autostart.target":  {},
	"bluetooth.target":              {},
	"printer.target":                {},
	"smartcard.target":              {},
	"sound.target":                  {},
	"tray.target":                   {},
	"network-online.target":         {},
	"local-fs.target":               {},
	"remote-fs.target":              {},
	"systemd-tmpfiles-setup.target": {},
}

var DefaultTarget = mustNames(defaultTarget)[0]

func mustNames(names ...string) []Name {
	out := make([]Name, len(names))
	for i, s := range names {
		n, err := ParseName(s)
		if err != nil {
			panic(err)
		}
		out[i] = n
	}
	return out
}

type Set struct {
	Units  map[Name]*Unit
	Errors map[Name]error
}

type index struct {
	fragments map[string]string
	dropins   map[string]map[string]string
	wants     map[string][]Name
	requires  map[string][]Name
}

func scan(dirs []string) (index, error) {
	idx := index{
		fragments: map[string]string{},
		dropins:   map[string]map[string]string{},
		wants:     map[string][]Name{},
		requires:  map[string][]Name{},
	}
	for _, dir := range dirs {
		entries, err := readDir(dir)
		if err != nil {
			return index{}, fmt.Errorf("reading unit directory %s: %w", dir, err)
		}
		for _, e := range entries {
			if err := idx.add(dir, e.Name()); err != nil {
				return index{}, err
			}
		}
	}
	for _, links := range []map[string][]Name{idx.wants, idx.requires} {
		for owner, members := range links {
			slices.SortFunc(members, Compare)
			links[owner] = slices.Compact(members)
		}
	}
	return idx, nil
}

func readDir(path string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	return entries, err
}

func (idx index) add(dir, name string) error {
	path := filepath.Join(dir, name)
	if owner, ok := strings.CutSuffix(name, wantsSuffix); ok {
		return members(idx.wants, owner, path)
	}
	if owner, ok := strings.CutSuffix(name, requiresSuffix); ok {
		return members(idx.requires, owner, path)
	}
	if strings.HasSuffix(name, dropInSuffix) {
		return idx.addDropIns(name, path)
	}
	if _, seen := idx.fragments[name]; seen {
		return nil
	}
	if _, err := ParseName(name); err == nil {
		idx.fragments[name] = path
	}
	return nil
}

func (idx index) addDropIns(name, path string) error {
	confs, err := readDir(path)
	if err != nil {
		return fmt.Errorf("reading drop-in directory %s: %w", path, err)
	}
	set := idx.dropins[name]
	if set == nil {
		set = make(map[string]string, len(confs))
		idx.dropins[name] = set
	}
	for _, c := range confs {
		if _, seen := set[c.Name()]; !seen && strings.HasSuffix(c.Name(), ConfSuffix) {
			set[c.Name()] = filepath.Join(path, c.Name())
		}
	}
	return nil
}

func members(dst map[string][]Name, owner, path string) error {
	entries, err := readDir(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	for _, e := range entries {
		n, err := ParseName(e.Name())
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		dst[owner] = append(dst[owner], n)
	}
	return nil
}

func Load(host Host, local *time.Location) (*Set, error) {
	idx, err := scan(host.UnitDirs())
	if err != nil {
		return nil, err
	}
	set := &Set{Units: make(map[Name]*Unit, len(idx.fragments)), Errors: map[Name]error{}}
	queue := make([]Name, 0, len(idx.fragments)+1)
	for name := range idx.fragments {
		n, err := ParseName(name)
		if err != nil {
			return nil, err
		}
		queue = append(queue, n)
	}
	for _, links := range []map[string][]Name{idx.wants, idx.requires} {
		for owner, members := range links {
			n, err := ParseName(owner)
			if err != nil {
				return nil, err
			}
			queue = append(queue, n)
			queue = append(queue, members...)
		}
	}
	queue = append(queue, DefaultTarget)
	for i := 0; i < len(queue); i++ {
		n := queue[i]
		if n.IsTemplate() || set.Units[n] != nil || set.Errors[n] != nil {
			continue
		}
		u, err := loadOne(idx, n, host, local)
		if err != nil {
			set.Errors[n] = err
			continue
		}
		set.Units[n] = u
		queue = append(queue, references(u)...)
	}
	return set, nil
}

func references(u *Unit) []Name {
	d := u.Deps
	out := slices.Concat(d.Wants, d.Requires, d.Requisite, d.BindsTo, d.PartOf, d.Conflicts, u.OnFailure, u.OnSuccess)
	if u.Timer != nil {
		out = append(out, u.Timer.Unit)
	}
	if u.Socket != nil {
		out = append(out, u.Socket.Service)
	}
	return out
}

func loadOne(idx index, n Name, host Host, local *time.Location) (*Unit, error) {
	if !n.Kind().Supported() {
		return nil, fmt.Errorf("%s units are not supported", n.Kind())
	}
	b := newBuilder(n, host, local)
	digest := sha256.New()
	fragment, ok := idx.fragments[n.String()]
	if !ok && n.IsInstance() {
		fragment, ok = idx.fragments[n.Template().String()]
	}
	switch {
	case ok:
		if err := b.read(fragment, digest); err != nil {
			return nil, err
		}
		b.u.Fragment = fragment
	case isBuiltin(n):
		b.u.Deps = cloneDeps(builtinTargets[n.String()])
		digest.Write([]byte("builtin " + n.String()))
	default:
		return nil, errors.New("unit file not found")
	}
	for _, path := range dropInPaths(idx, n) {
		if err := b.read(path, digest); err != nil {
			return nil, err
		}
		b.u.DropIns = append(b.u.DropIns, path)
	}
	addMembers(b.u, idx)
	if err := b.finish(); err != nil {
		return nil, fmt.Errorf("%s: %w", b.source(), err)
	}
	b.u.Digest = hex.EncodeToString(digest.Sum(nil))
	return b.u, nil
}

func isBuiltin(n Name) bool {
	_, ok := builtinTargets[n.String()]
	return ok
}

func cloneDeps(d Deps) Deps {
	return Deps{
		Wants:     slices.Clone(d.Wants),
		Requires:  slices.Clone(d.Requires),
		Requisite: slices.Clone(d.Requisite),
		BindsTo:   slices.Clone(d.BindsTo),
		PartOf:    slices.Clone(d.PartOf),
		Conflicts: slices.Clone(d.Conflicts),
		After:     slices.Clone(d.After),
		Before:    slices.Clone(d.Before),
	}
}

func (b *builder) source() string {
	if b.u.Fragment != "" {
		return b.u.Fragment
	}
	return b.u.Name.String()
}

func (b *builder) read(path string, digest hash.Hash) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	digest.Write([]byte(filepath.Base(path)))
	digest.Write([]byte{0})
	digest.Write(data)
	digest.Write([]byte{0})
	if err := parseUnitFile(string(data), b.apply); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func dropInPaths(idx index, n Name) []string {
	dirs := []string{n.Kind().String() + dropInSuffix}
	if n.IsInstance() {
		dirs = append(dirs, n.Template().String()+dropInSuffix)
	}
	dirs = append(dirs, n.String()+dropInSuffix)
	merged := map[string]string{}
	for _, d := range dirs {
		maps.Copy(merged, idx.dropins[d])
	}
	out := make([]string, 0, len(merged))
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		out = append(out, merged[name])
	}
	return out
}

func addMembers(u *Unit, idx index) {
	for _, link := range []struct {
		members []Name
		dst     *[]Name
	}{{idx.wants[u.Name.String()], &u.Deps.Wants}, {idx.requires[u.Name.String()], &u.Deps.Requires}} {
		for _, m := range link.members {
			if !slices.Contains(*link.dst, m) {
				*link.dst = append(*link.dst, m)
			}
		}
	}
}
