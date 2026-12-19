package nixlog

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stubbedev/phix/internal/storepath"
	"github.com/stubbedev/phix/internal/ui"
)

const (
	benchSubstitutions  = 2000
	benchBuilds         = 500
	benchConcurrency    = 8
	benchFrameWidth     = 120
	benchFrameHeight    = 40
	benchNarBytes       = 3 << 20
	benchUnpackedBytes  = 4 * benchNarBytes
	benchProgressSteps  = 8
	benchUnpackSteps    = 4
	benchLogLinesPerPhs = 10
	benchIDBase         = 4551140620369920
	nixBase32           = "0123456789abcdfghijklmnpqrsvwxyz"
)

var (
	benchSubstituters = []string{"https://cache.nixos.org", "https://nix-community.cachix.org", "https://nix.stubbe.dev/c/default/default"}
	benchPhases       = []string{"unpackPhase", "patchPhase", "configurePhase", "buildPhase", "installPhase"}
)

func benchHash(i int) string {
	var b [32]byte
	x := uint64(i)*0x9e3779b97f4a7c15 + 1
	for j := range b {
		x ^= x >> 33
		x *= 0xff51afd7ed558ccd
		b[j] = nixBase32[x%uint64(len(nixBase32))]
	}
	return string(b[:])
}

func benchStorePath(i int, name string) string {
	return storepath.Dir + benchHash(i) + "-" + name + "-" + strconv.Itoa(i%7) + "." + strconv.Itoa(i%13)
}

func benchDrv(i int) string {
	return benchStorePath(benchSubstitutions+i, "pkg"+strconv.Itoa(i)) + ".drv"
}

var benchGraph = sync.OnceValue(func() map[string][]string {
	graph := make(map[string][]string, benchBuilds)
	for i := range benchBuilds {
		var inputs []string
		for _, child := range []int{2*i + 1, 2*i + 2} {
			if child < benchBuilds {
				inputs = append(inputs, benchDrv(child))
			}
		}
		graph[benchDrv(i)] = inputs
	}
	return graph
})

func benchInputs(drvPath string) ([]string, error) { return benchGraph()[drvPath], nil }

type streamWriter struct {
	ids int
}

func (w *streamWriter) id() string {
	w.ids++
	return strconv.Itoa(benchIDBase + w.ids)
}

func jsonString(s string) string { return strconv.Quote(s) }

func startLine(id, parent string, typ ActivityType, level Level, text string, fields string) string {
	return linePrefix + `{"action":"start","fields":[` + fields + `],"id":` + id + `,"level":` + strconv.Itoa(int(level)) + `,"parent":` + parent + `,"text":` + jsonString(text) + `,"type":` + strconv.Itoa(int(typ)) + `}`
}

func stopLine(id string) string { return linePrefix + `{"action":"stop","id":` + id + `}` }

func resultLine(id string, typ ResultType, fields string) string {
	return linePrefix + `{"action":"result","fields":[` + fields + `],"id":` + id + `,"type":` + strconv.Itoa(int(typ)) + `}`
}

func msgLine(level Level, msg string) string {
	return linePrefix + `{"action":"msg","level":` + strconv.Itoa(int(level)) + `,"msg":` + jsonString(msg) + `}`
}

func ints(vs ...int) string {
	parts := make([]string, len(vs))
	for i, v := range vs {
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ",")
}

func (w *streamWriter) substitution(i int, realise string) []string {
	path := benchStorePath(i, "lib"+strconv.Itoa(i))
	sub := benchSubstituters[i%len(benchSubstituters)]
	substitute, copyPath, transfer := w.id(), w.id(), w.id()
	lines := []string{
		startLine(substitute, realise, ActivitySubstitute, LevelInfo+1, "substituting '"+path+"'", jsonString(path)+","+jsonString(sub)),
		startLine(copyPath, substitute, ActivityCopyPath, LevelInfo, "copying path '"+path+"' from '"+sub+"'", jsonString(path)+","+jsonString(sub)+`,"local"`),
		startLine(transfer, copyPath, ActivityFileTransfer, LevelInfo+1, "downloading '"+sub+"/nar/"+benchHash(i)+".nar.zst'", jsonString(sub+"/nar/"+benchHash(i)+".nar.zst")),
	}
	for step := range benchProgressSteps + 1 {
		lines = append(lines, resultLine(transfer, ResultProgress, ints(benchNarBytes*step/benchProgressSteps, benchNarBytes, 0, 0)))
	}
	lines = append(lines, stopLine(transfer))
	for step := range benchUnpackSteps + 1 {
		lines = append(lines, resultLine(copyPath, ResultProgress, ints(benchUnpackedBytes*step/benchUnpackSteps, benchUnpackedBytes, 0, 0)))
	}
	return append(lines, stopLine(copyPath), stopLine(substitute))
}

func (w *streamWriter) build(i int, parent string) []string {
	id := w.id()
	drv := benchDrv(i)
	lines := []string{startLine(id, parent, ActivityBuild, LevelInfo, "building '"+drv+"'", jsonString(drv)+`,"",1,1`)}
	for _, phase := range benchPhases {
		lines = append(lines, resultLine(id, ResultSetPhase, jsonString(phase)))
		for n := range benchLogLinesPerPhs {
			lines = append(lines, resultLine(id, ResultBuildLogLine, jsonString(phase+": compiling src/file"+strconv.Itoa(n)+".c -O2 -Wall")))
		}
	}
	return append(lines, stopLine(id))
}

type job struct {
	lines  []string
	onDone func() string
}

func interleave(jobs []job, concurrency int) []string {
	var out []string
	active := make([]job, 0, concurrency)
	next := 0
	for next < len(jobs) || len(active) > 0 {
		for len(active) < concurrency && next < len(jobs) {
			active = append(active, jobs[next])
			next++
		}
		kept := active[:0]
		for _, j := range active {
			out = append(out, j.lines[0])
			if j.lines = j.lines[1:]; len(j.lines) > 0 {
				kept = append(kept, j)
				continue
			}
			out = append(out, j.onDone())
		}
		active = kept
	}
	return out
}

func benchStream() []string {
	w := &streamWriter{}
	eval, query := w.id(), w.id()
	lines := []string{
		startLine(eval, "0", 0, LevelInfo+1, "evaluating derivation 'flake:x#nixosConfigurations.host'", ""),
		stopLine(eval),
		startLine(query, "0", 0, LevelInfo+3, "querying info about missing paths", ""),
		stopLine(query),
		msgLine(LevelInfo, "these "+strconv.Itoa(benchBuilds)+" derivations will be built:"),
	}
	for i := range benchBuilds {
		lines = append(lines, msgLine(LevelInfo, "  "+benchDrv(i)))
	}
	lines = append(lines, msgLine(LevelInfo, "these "+strconv.Itoa(benchSubstitutions)+" paths will be fetched (5.9 GiB download, 23.4 GiB unpacked):"))
	for i := range benchSubstitutions {
		lines = append(lines, msgLine(LevelInfo, "  "+benchStorePath(i, "lib"+strconv.Itoa(i))))
	}
	realise, copies, builds := w.id(), w.id(), w.id()
	lines = append(lines,
		startLine(realise, "0", ActivityRealise, 0, "", ""),
		startLine(copies, "0", ActivityCopyPaths, 0, "", ""),
		startLine(builds, "0", ActivityBuilds, 0, "", ""),
		resultLine(realise, ResultSetExpected, ints(int(ActivityFileTransfer), benchSubstitutions*benchNarBytes)),
		resultLine(realise, ResultSetExpected, ints(int(ActivityCopyPath), benchSubstitutions*benchUnpackedBytes)),
		resultLine(builds, ResultProgress, ints(0, benchBuilds, 0, 0)),
		resultLine(copies, ResultProgress, ints(0, benchSubstitutions, 0, 0)),
	)
	copied, built := 0, 0
	jobs := make([]job, 0, benchSubstitutions+benchBuilds)
	for i := range benchSubstitutions {
		jobs = append(jobs, job{lines: w.substitution(i, realise), onDone: func() string {
			copied++
			return resultLine(copies, ResultProgress, ints(copied, benchSubstitutions, benchConcurrency, 0))
		}})
		if b := i * benchBuilds / benchSubstitutions; i%(benchSubstitutions/benchBuilds) == 0 {
			jobs = append(jobs, job{lines: w.build(benchBuilds-1-b, builds), onDone: func() string {
				built++
				return resultLine(builds, ResultProgress, ints(built, benchBuilds, 1, 0))
			}})
		}
	}
	lines = append(lines, interleave(jobs, benchConcurrency)...)
	return append(lines, stopLine(builds), stopLine(copies), stopLine(realise))
}

func benchLines(b *testing.B) [][]byte {
	b.Helper()
	stream := benchStream()
	out := make([][]byte, len(stream))
	for i, l := range stream {
		out[i] = []byte(l)
	}
	return out
}

func benchClock(i int) time.Time { return epoch.Add(time.Duration(i) * time.Millisecond) }

func BenchmarkParse(b *testing.B) {
	lines := benchLines(b)
	var size int64
	for _, l := range lines {
		size += int64(len(l))
	}
	b.SetBytes(size / int64(len(lines)))
	b.ReportAllocs()
	var d decoder
	for i := range b.N {
		if _, _, err := d.decode(lines[i%len(lines)]); err != nil {
			b.Fatal(err)
		}
	}
}

func applyStream(b *testing.B, s *State, lines [][]byte) {
	b.Helper()
	var d decoder
	var out []Line
	for i, l := range lines {
		ev, _, err := d.decode(l)
		if err == nil {
			out, err = s.Apply(ev, benchClock(i), out[:0])
		}
		if err != nil {
			b.Fatal(err)
		}
	}
}

func benchOptions() Options {
	return Options{Live: true, Inputs: benchInputs}
}

func BenchmarkStateApply(b *testing.B) {
	lines := benchLines(b)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		applyStream(b, NewState(benchOptions(), epoch), lines)
	}
}

func midStream(b *testing.B) (*State, time.Time) {
	b.Helper()
	lines := benchLines(b)
	half := len(lines) / 2
	s := NewState(benchOptions(), epoch)
	applyStream(b, s, lines[:half])
	return s, benchClock(half)
}

func BenchmarkFrame(b *testing.B) {
	s, now := midStream(b)
	view := View{Style: ui.NewStyle(true, &ui.Unicode), Width: benchFrameWidth, Height: benchFrameHeight}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		s.Frame(view, now.Add(time.Duration(i)*time.Second))
	}
}

func BenchmarkRedraw(b *testing.B) {
	s, now := midStream(b)
	clock := now
	r := NewRenderer(io.Discard, Config{Style: ui.NewStyle(true, &ui.Unicode), Width: benchFrameWidth, Height: benchFrameHeight, Now: func() time.Time { return clock }})
	r.state = s
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		clock = clock.Add(time.Second)
		r.redraw()
		r.flush()
	}
}

func BenchmarkConsumePlain(b *testing.B) {
	lines := benchLines(b)
	stream := bytes.Join(lines, []byte("\n"))
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		now := epoch
		r := NewRenderer(io.Discard, Config{BuildLogs: true, Inputs: benchInputs, Now: fixedClock(&now)})
		if err := r.Consume(bytes.NewReader(stream)); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkThroughput(b *testing.B) {
	var tp throughput
	b.ReportAllocs()
	for i := range b.N {
		at := benchClock(i * 10)
		tp.record(at, int64(i)*4096)
		tp.perSecond(at)
	}
}

func BenchmarkDownloadRow(b *testing.B) {
	s, now := midStream(b)
	st := ui.NewStyle(true, &ui.Unicode)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		s.downloadRow(st, now.Add(time.Duration(i)*time.Millisecond))
	}
}
