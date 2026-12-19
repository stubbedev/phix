package closure

import (
	"cmp"
	"slices"

	"github.com/stubbedev/phix/internal/storepath"
)

const minHiddenSizeDelta = 1 << 20

type Status int

const (
	Changed Status = iota + 1
	Upgraded
	Downgraded
	Added
	Removed
)

type group int

const (
	groupChanged group = iota
	groupAdded
	groupRemoved
)

func (s Status) group() group {
	switch s {
	case Added:
		return groupAdded
	case Removed:
		return groupRemoved
	}
	return groupChanged
}

type Selection int

const (
	Unselected Selection = iota
	Selected
	NewlySelected
	NewlyUnselected
)

func selectionOf(wasSelected, isSelected bool) Selection {
	switch {
	case wasSelected && isSelected:
		return Selected
	case isSelected:
		return NewlySelected
	case wasSelected:
		return NewlyUnselected
	}
	return Unselected
}

type versionKey struct {
	version Version
	present bool
}

type amount struct {
	key   versionKey
	count int
}

type changeKind int

const (
	changePair changeKind = iota
	changeAmount
	changeRemoved
	changeAdded
)

type change struct {
	kind changeKind
	old  amount
	new  amount
}

type PackageDiff struct {
	Name      string
	Status    Status
	Selection Selection
	SizeDelta int64
	changes   []change
	omitted   bool
}

func (p PackageDiff) shown(full bool) bool {
	return full || len(p.changes) > 0 || abs(p.SizeDelta) >= minHiddenSizeDelta
}

type Report struct {
	Packages     []PackageDiff
	PathsOld     int
	PathsNew     int
	PathsAdded   int
	PathsRemoved int
	SizeOld      int64
	SizeNew      int64
}

func (r Report) Hidden(full bool) int {
	n := 0
	for _, p := range r.Packages {
		if !p.shown(full) {
			n++
		}
	}
	return n
}

type packageVersions struct {
	name    string
	old     []amount
	new     []amount
	oldSize int64
	newSize int64
}

func countVersion(amounts []amount, key versionKey) []amount {
	for i := range amounts {
		if amounts[i].key == key {
			amounts[i].count++
			return amounts
		}
	}
	return append(amounts, amount{key: key, count: 1})
}

func findVersion(amounts []amount, key versionKey) (int, bool) {
	for _, a := range amounts {
		if a.key == key {
			return a.count, true
		}
	}
	return 0, false
}

func Diff(oldC, newC Closure) Report {
	r := Report{PathsOld: len(oldC.Sizes), PathsNew: len(newC.Sizes)}
	index := make(map[string]int, len(newC.Sizes))
	packages := make([]packageVersions, 0, len(newC.Sizes))
	entry := func(name string) *packageVersions {
		i, ok := index[name]
		if !ok {
			i = len(packages)
			index[name] = i
			packages = append(packages, packageVersions{name: name})
		}
		return &packages[i]
	}
	for path, size := range oldC.Sizes {
		r.SizeOld += size
		if _, ok := newC.Sizes[path]; !ok {
			r.PathsRemoved++
		}
		name, key := packageOf(path)
		p := entry(name)
		p.old = countVersion(p.old, key)
		p.oldSize += size
	}
	for path, size := range newC.Sizes {
		r.SizeNew += size
		if _, ok := oldC.Sizes[path]; !ok {
			r.PathsAdded++
		}
		name, key := packageOf(path)
		p := entry(name)
		p.new = countVersion(p.new, key)
		p.newSize += size
	}
	for i := range packages {
		p := &packages[i]
		d, ok := diffPackage(p)
		if !ok {
			continue
		}
		d.Selection = selectionOf(oldC.Selected[p.name], newC.Selected[p.name])
		r.Packages = append(r.Packages, d)
	}
	slices.SortFunc(r.Packages, func(a, b PackageDiff) int {
		return cmp.Or(cmp.Compare(a.Status.group(), b.Status.group()), cmp.Compare(a.Name, b.Name))
	})
	return r
}

func packageOf(path string) (string, versionKey) {
	name, v, ok := storepath.SplitVersion(storepath.Name(path))
	return name, versionKey{version: Version(v), present: ok}
}

func diffPackage(p *packageVersions) (PackageDiff, bool) {
	d := PackageDiff{Name: p.name, SizeDelta: p.newSize - p.oldSize}
	var removed, added []amount
	for _, o := range p.old {
		newCount, ok := findVersion(p.new, o.key)
		switch {
		case !ok:
			removed = append(removed, o)
		case newCount != o.count:
			d.changes = append(d.changes, change{kind: changeAmount, old: o, new: amount{o.key, newCount}})
		default:
			d.omitted = true
		}
	}
	for _, n := range p.new {
		if _, ok := findVersion(p.old, n.key); !ok {
			added = append(added, n)
		}
	}
	if len(removed) == 0 && len(added) == 0 && len(d.changes) == 0 {
		d.Status = Changed
		return d, d.SizeDelta != 0
	}
	slices.SortFunc(d.changes, func(a, b change) int { return compareKeys(a.old.key, b.old.key) })
	slices.SortFunc(removed, compareAmounts)
	slices.SortFunc(added, compareAmounts)
	pairs := min(len(removed), len(added))
	orderings := make(map[ordering]bool)
	var changes []change
	for i := range pairs {
		changes = append(changes, change{kind: changePair, old: removed[i], new: added[i]})
		orderings[pairOrdering(removed[i].key, added[i].key)] = true
	}
	changes = append(changes, d.changes...)
	for _, a := range removed[pairs:] {
		changes = append(changes, change{kind: changeRemoved, old: a})
	}
	for _, a := range added[pairs:] {
		changes = append(changes, change{kind: changeAdded, new: a})
	}
	d.changes = changes
	d.Status = packageStatus(len(p.old) == 0, len(p.new) == 0, orderings)
	return d, true
}

func packageStatus(wasAbsent, isAbsent bool, orderings map[ordering]bool) Status {
	switch {
	case wasAbsent:
		return Added
	case isAbsent:
		return Removed
	case len(orderings) == 1 && orderings[newer]:
		return Upgraded
	case len(orderings) == 1 && orderings[older]:
		return Downgraded
	}
	return Changed
}

func pairOrdering(oldKey, newKey versionKey) ordering {
	if !oldKey.present || !newKey.present {
		return unordered
	}
	return compareVersions(oldKey.version, newKey.version)
}

func compareAmounts(a, b amount) int { return compareKeys(a.key, b.key) }

func compareKeys(a, b versionKey) int {
	if a.present != b.present {
		if a.present {
			return 1
		}
		return -1
	}
	switch compareVersions(a.version, b.version) {
	case newer:
		return -1
	case older:
		return 1
	}
	return cmp.Compare(a.version, b.version)
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
