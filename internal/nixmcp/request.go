package nixmcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stubbedev/phix/internal/storepath"
)

const (
	argAction  = "action"
	argQuery   = "query"
	argSource  = "source"
	argType    = "type"
	argChannel = "channel"
	argLimit   = "limit"
	argVersion = "version"
	argSystem  = "system"
	argPackage = "package"

	defaultChannel = channelUnstable
	latestVersion  = "latest"
	browseAlias    = "options"
	queryExample   = `{"action": "search", "query": "firefox"}`
	storeExample   = `{"action": "store", "type": "ls", "query": "/nix/store/<hash>-<name>"}`
)

type nixArgs struct {
	Action  string `json:"action"`
	Query   string `json:"query"`
	Source  string `json:"source"`
	Type    string `json:"type"`
	Channel string `json:"channel"`
	Limit   intArg `json:"limit"`
	Version string `json:"version"`
	System  string `json:"system"`
}

type versionsArgs struct {
	Package string `json:"package"`
	Version string `json:"version"`
	Limit   intArg `json:"limit"`
}

type intArg struct {
	value int
	set   bool
}

func (a *intArg) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		return nil
	}
	text := string(b)
	if b[0] == '"' {
		if err := json.Unmarshal(b, &text); err != nil {
			return err
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || f != math.Trunc(f) || math.Abs(f) > math.MaxInt32 {
		return fmt.Errorf("want an integer, got %s", b)
	}
	a.value, a.set = int(f), true
	return nil
}

type limitRange struct{ def, max int }

var (
	resultLimit  = limitRange{def: 20, max: 100}
	lineLimit    = limitRange{def: 500, max: 2000}
	versionLimit = limitRange{def: 10, max: 50}
)

func (r limitRange) String() string { return "1-" + strconv.Itoa(r.max) }

func (r limitRange) resolve(a intArg, scope string) (int, error) {
	if !a.set {
		return r.def, nil
	}
	if a.value < 1 || a.value > r.max {
		msg := "Limit must be " + r.String()
		if scope != "" {
			msg += " for " + scope
		}
		return 0, fail(codeError, msg)
	}
	return a.value, nil
}

type named interface{ ~int }

type nameTable[T named] []string

func (t nameTable[T]) parse(s string) (T, bool) {
	i := slices.Index(t, s)
	return T(max(i, 0)), i >= 0
}

func (t nameTable[T]) list() string { return strings.Join(t, ", ") }

type action int

const (
	actionSearch action = iota
	actionInfo
	actionStats
	actionBrowse
	actionChannels
	actionFlakeInputs
	actionCache
	actionStore
)

var actionNames = nameTable[action]{"search", "info", "stats", "browse", "channels", "flake-inputs", "cache", "store"}

func (a action) String() string { return actionNames[a] }

type searchKind int

const (
	searchPackages searchKind = iota
	searchOptions
	searchPrograms
	searchFlakes
)

var searchKindNames = nameTable[searchKind]{"packages", "options", "programs", "flakes"}

func (k searchKind) String() string { return searchKindNames[k] }

type infoKind int

const (
	infoPackage infoKind = iota
	infoOption
)

var infoKindNames = nameTable[infoKind]{"package", "option"}

func parseInfoKind(s string) (infoKind, bool) {
	return infoKindNames.parse(strings.TrimSuffix(s, "s"))
}

type flakeOp int

const (
	flakeList flakeOp = iota
	flakeLs
	flakeRead
)

var flakeOpNames = nameTable[flakeOp]{"list", "ls", "read"}

type storeOp int

const (
	storeLs storeOp = iota
	storeRead
)

var storeOpNames = nameTable[storeOp]{"ls", "read"}

func decodeArgs(raw json.RawMessage, out any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fail(codeError, "invalid arguments: "+err.Error())
	}
	return nil
}

func parseNix(raw json.RawMessage) (command, error) {
	var a nixArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	name := a.Action
	if name == browseAlias {
		name = actionBrowse.String()
	}
	act, ok := actionNames.parse(name)
	if !ok {
		return nil, fail(codeError, fmt.Sprintf("Unknown action: %q. Must be one of: %s. Example: %s",
			a.Action, actionNames.list(), queryExample))
	}
	switch act {
	case actionSearch:
		return parseSearch(a)
	case actionInfo:
		return parseInfo(a)
	case actionStats:
		return parseStats(a)
	case actionBrowse:
		return parseBrowse(a)
	case actionChannels:
		return channelsCmd{}, checkResultLimit(a)
	case actionFlakeInputs:
		return parseFlakeInputs(a)
	case actionCache:
		return parseCache(a)
	default:
		return parseStore(a)
	}
}

func checkResultLimit(a nixArgs) error {
	_, err := resultLimit.resolve(a.Limit, "")
	return err
}

func parseSourceArg(s string) (source, bool) {
	if s == "" {
		return sourceNixOS, true
	}
	return sourceNames.parse(s)
}

func availableSource(name string, unknown func() error) (source, error) {
	src, ok := parseSourceArg(name)
	if !ok {
		return 0, unknown()
	}
	if msg := sourceSpecs[src].unavailable; msg != "" {
		return 0, fail(codeUnavailable, msg)
	}
	return src, nil
}

func unknownSource(name, accepted string) func() error {
	return func() error { return fail(codeError, fmt.Sprintf("Unknown source: %q. %s.", name, accepted)) }
}

func parseSearch(a nixArgs) (command, error) {
	limit, err := resultLimit.resolve(a.Limit, "")
	if err != nil {
		return nil, err
	}
	if a.Query == "" {
		return nil, fail(codeError, "Query required for search. Example: "+queryExample)
	}
	src, err := availableSource(a.Source, unknownSource(a.Source, "Must be one of: "+sourceNames.list()))
	if err != nil {
		return nil, err
	}
	kind := searchPackages
	if sourceSpecs[src].kinded && a.Type != "" {
		var ok bool
		if kind, ok = searchKindNames.parse(a.Type); !ok {
			return nil, fail(codeError, fmt.Sprintf("For source=%s, type must be one of: %s. "+
				`Example: {"action": "search", "query": "nginx", "type": "options"}`, src, searchKindNames.list()))
		}
	}
	return searchCmd{source: src, kind: kind, query: a.Query, limit: limit, channel: channelOrDefault(a.Channel)}, nil
}

func parseInfo(a nixArgs) (command, error) {
	if err := checkResultLimit(a); err != nil {
		return nil, err
	}
	if a.Query == "" {
		return nil, fail(codeError, `Name required for info. Example: {"action": "info", "query": "firefox"}`)
	}
	src, err := availableSource(a.Source, unknownSource(a.Source, "For action=info, must be one of: "+sourcesWith(hasInfo)))
	if err != nil {
		return nil, err
	}
	if !hasInfo(sourceSpecs[src]) {
		return nil, fail(codeError, fmt.Sprintf("action=info is not supported for source=%s. Use action=search instead. "+
			`Example: {"action": "search", "source": %q, "query": %q}.`, src, src.String(), a.Query))
	}
	kind := infoPackage
	if sourceSpecs[src].kinded && a.Type != "" {
		var ok bool
		if kind, ok = parseInfoKind(a.Type); !ok {
			return nil, fail(codeError, fmt.Sprintf("For source=%s, type must be one of: %s. "+
				`Example: {"action": "info", "query": "services.nginx.enable", "type": "option"}`, src, infoKindNames.list()))
		}
	}
	return infoCmd{source: src, kind: kind, query: a.Query, channel: channelOrDefault(a.Channel)}, nil
}

func parseStats(a nixArgs) (command, error) {
	if err := checkResultLimit(a); err != nil {
		return nil, err
	}
	src, err := availableSource(a.Source, unknownSource(a.Source, "For action=stats, must be one of: "+sourcesWith(hasStats)))
	if err != nil {
		return nil, err
	}
	if !hasStats(sourceSpecs[src]) {
		return nil, fail(codeError, fmt.Sprintf("Stats not available for source=%s.", src))
	}
	return statsCmd{source: src, channel: channelOrDefault(a.Channel)}, nil
}

func parseBrowse(a nixArgs) (command, error) {
	if err := checkResultLimit(a); err != nil {
		return nil, err
	}
	unsupported := func() error {
		return fail(codeError, fmt.Sprintf("action=browse only supports source in: %s. "+
			`Example: {"action": "browse", "query": "programs", "source": "darwin"}`, sourcesWith(hasBrowse)))
	}
	src, err := availableSource(a.Source, unsupported)
	switch {
	case err != nil:
		return nil, err
	case hasBrowse(sourceSpecs[src]):
		return browseCmd{source: src, prefix: a.Query}, nil
	case sourceSpecs[src].browseHint != "":
		return nil, fail(codeError, sourceSpecs[src].browseHint)
	default:
		return nil, unsupported()
	}
}

func parseFlakeInputs(a nixArgs) (command, error) {
	opName := a.Type
	if opName == "" || opName == searchPackages.String() {
		opName = flakeList.String()
	}
	op, ok := flakeOpNames.parse(opName)
	if !ok {
		return nil, fail(codeError, fmt.Sprintf("Type must be one of: %s for %s", flakeOpNames.list(), actionFlakeInputs))
	}
	limits := resultLimit
	if op == flakeRead {
		limits = lineLimit
	}
	limit, err := limits.resolve(a.Limit, actionFlakeInputs.String()+" "+op.String())
	if err != nil {
		return nil, err
	}
	var dir string
	if _, known := parseSourceArg(a.Source); !known {
		dir = a.Source
	}
	cmd := flakeInputsCmd{dir: dir, op: op, query: a.Query, limit: limit}
	switch {
	case op == flakeLs && a.Query == "":
		return nil, fail(codeError, "Query required for ls (input name or input:path)")
	case op == flakeRead && a.Query == "":
		return nil, fail(codeError, "Query required for read (input:path format)")
	}
	return cmd, nil
}

func (o flakeOp) String() string { return flakeOpNames[o] }

func parseCache(a nixArgs) (command, error) {
	if err := checkResultLimit(a); err != nil {
		return nil, err
	}
	if a.Query == "" {
		return nil, fail(codeError, "Package name required for cache action")
	}
	return cacheCmd{pkg: a.Query, version: firstNonEmpty(a.Version, latestVersion), system: a.System}, nil
}

func (o storeOp) String() string { return storeOpNames[o] }

func parseStore(a nixArgs) (command, error) {
	op, ok := storeOpNames.parse(a.Type)
	if !ok {
		return nil, fail(codeError, fmt.Sprintf("Type must be one of: %s for %s. Example: %s", storeOpNames.list(), actionStore, storeExample))
	}
	limit, err := lineLimit.resolve(a.Limit, actionStore.String()+" "+op.String())
	if err != nil {
		return nil, err
	}
	if a.Query == "" {
		return nil, fail(codeError, "Query required for store (absolute "+storepath.Dir+" path). Example: "+storeExample)
	}
	return storeCmd{op: op, path: a.Query, limit: limit}, nil
}

var pkgNameRe = regexp.MustCompile(`^[a-zA-Z0-9\-_.]+$`)

func parseVersions(raw json.RawMessage) (command, error) {
	var a versionsArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	pkg := strings.TrimSpace(a.Package)
	if pkg == "" {
		return nil, fail(codeError, "Package name required")
	}
	if !pkgNameRe.MatchString(pkg) {
		return nil, fail(codeError, "Invalid package name")
	}
	limit, err := versionLimit.resolve(a.Limit, "")
	if err != nil {
		return nil, err
	}
	return versionsCmd{pkg: pkg, version: a.Version, limit: limit}, nil
}

func channelOrDefault(c string) string { return firstNonEmpty(c, defaultChannel) }
