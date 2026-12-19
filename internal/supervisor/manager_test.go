package supervisor

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stubbedev/phix/internal/unit"
)

type fakeTimer struct {
	at   time.Time
	f    func()
	c    *fakeClock
	done bool
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.done
	t.done = true
	return was
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	settle func()
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.now.Add(d), f: f, c: c}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeClock) due(until time.Time) *fakeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = slices.DeleteFunc(c.timers, func(t *fakeTimer) bool { return t.done })
	var next *fakeTimer
	for _, t := range c.timers {
		if !t.at.After(until) && (next == nil || t.at.Before(next.at)) {
			next = t
		}
	}
	if next == nil {
		c.now = until
		return nil
	}
	next.done = true
	if next.at.After(c.now) {
		c.now = next.at
	}
	return next
}

func (c *fakeClock) advance(d time.Duration) {
	until := c.Now().Add(d)
	for t := c.due(until); t != nil; t = c.due(until) {
		t.f()
		c.settle()
	}
	c.settle()
}

func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.done {
			n++
		}
	}
	return n
}

var epoch = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

const fixedRandomization = 7 * time.Second

type testManager struct {
	*harness
	m     *Manager
	clock *fakeClock
}

func (h *harness) manager() *testManager {
	h.t.Helper()
	clock := &fakeClock{now: epoch}
	fx := effects{clock: clock, random: func(limit time.Duration) time.Duration { return min(limit, fixedRandomization) }, local: time.UTC}
	m := newManager(h.layout, Program{}, os.Environ(), fx)
	if err := h.layout.prepare(); err != nil {
		h.t.Fatal(err)
	}
	if err := m.loadUnits(); err != nil {
		h.t.Fatal(err)
	}
	go m.loop()
	clock.settle = func() { m.ask(func() Response { return Response{} }) }
	h.t.Cleanup(func() {
		m.post(m.beginShutdown)
		select {
		case <-m.done:
		case <-time.After(10 * time.Second):
			h.t.Error("the manager did not shut down")
		}
	})
	return &testManager{harness: h, m: m, clock: clock}
}

func (tm *testManager) do(f func(m *Manager)) {
	tm.m.ask(func() Response {
		f(tm.m)
		return Response{}
	})
	tm.clock.settle()
}

func (tm *testManager) start(name string) error {
	errs := make(chan error, 1)
	tm.do(func(m *Manager) { m.enqueueStart(tm.name(name), func(err error) { errs <- err }) })
	return <-errs
}

func (tm *testManager) stop(name string) error {
	errs := make(chan error, 1)
	tm.do(func(m *Manager) { m.enqueueStop(tm.name(name), false, func(err error) { errs <- err }) })
	return <-errs
}

func (tm *testManager) name(s string) unit.Name {
	tm.t.Helper()
	n, err := unit.ParseName(s)
	if err != nil {
		tm.t.Fatal(err)
	}
	return n
}

func (tm *testManager) state(name string) UnitStatus {
	tm.t.Helper()
	r := tm.m.ask(func() Response { return tm.m.status([]string{name}) })
	if r.Error != "" {
		tm.t.Fatalf("status %s: %s", name, r.Error)
	}
	return r.Status[0]
}

func (tm *testManager) actives(names ...string) []ActiveState {
	out := make([]ActiveState, len(names))
	for i, n := range names {
		out[i] = tm.state(n).Active
	}
	return out
}

func TestDependencyResolution(t *testing.T) {
	type step struct {
		start, stop string
		wantErr     string
	}
	cases := []struct {
		name  string
		units map[string]string
		steps []step
		check []string
		want  []ActiveState
	}{
		{
			name: "wants, requires and binds pull units in",
			units: map[string]string{
				"a.target": "[Unit]\nWants=b.target\nRequires=c.target\nBindsTo=d.target\n",
				"b.target": "", "c.target": "", "d.target": "",
			},
			steps: []step{{start: "a.target"}},
			check: []string{"a.target", "b.target", "c.target", "d.target"},
			want:  []ActiveState{StateActive, StateActive, StateActive, StateActive},
		},
		{
			name: "a failed requirement fails the start, a failed want does not",
			units: map[string]string{
				"a.target":    "[Unit]\nWants=w.target\nRequires=r.target\nAfter=r.target\n",
				"w.target":    "[Unit]\nAssertPathExists=/nonexistent/phix\n",
				"r.target":    "[Unit]\nAssertPathExists=/nonexistent/phix\n",
				"ok.target":   "[Unit]\nWants=w.target\n",
				"lone.target": "",
			},
			steps: []step{{start: "a.target", wantErr: "dependency r.target failed"}, {start: "ok.target"}},
			check: []string{"a.target", "w.target", "r.target", "ok.target"},
			want:  []ActiveState{StateInactive, StateFailed, StateFailed, StateActive},
		},
		{
			name: "a missing requirement refuses the start",
			units: map[string]string{
				"a.target": "[Unit]\nRequires=missing.target\n",
			},
			steps: []step{{start: "a.target", wantErr: "missing.target"}},
			check: []string{"a.target"},
			want:  []ActiveState{StateInactive},
		},
		{
			name: "requisite needs an active unit",
			units: map[string]string{
				"a.target": "[Unit]\nRequisite=q.target\n",
				"q.target": "",
			},
			steps: []step{{start: "a.target", wantErr: "requisite q.target is not active"}, {start: "q.target"}, {start: "a.target"}},
			check: []string{"a.target", "q.target"},
			want:  []ActiveState{StateActive, StateActive},
		},
		{
			name: "conflicts stop the other unit",
			units: map[string]string{
				"a.target": "[Unit]\nConflicts=b.target\n",
				"b.target": "",
			},
			steps: []step{{start: "b.target"}, {start: "a.target"}},
			check: []string{"a.target", "b.target"},
			want:  []ActiveState{StateActive, StateInactive},
		},
		{
			name: "stopping a unit stops what requires, binds to or is part of it",
			units: map[string]string{
				"base.target": "",
				"req.target":  "[Unit]\nRequires=base.target\n",
				"bind.target": "[Unit]\nBindsTo=base.target\n",
				"part.target": "[Unit]\nPartOf=base.target\n",
				"want.target": "[Unit]\nWants=base.target\n",
			},
			steps: []step{{start: "req.target"}, {start: "bind.target"}, {start: "part.target"}, {start: "want.target"}, {stop: "base.target"}},
			check: []string{"base.target", "req.target", "bind.target", "part.target", "want.target"},
			want:  []ActiveState{StateInactive, StateInactive, StateInactive, StateInactive, StateActive},
		},
		{
			name: "ordering cycles still start",
			units: map[string]string{
				"a.target": "[Unit]\nWants=b.target\nAfter=b.target\n",
				"b.target": "[Unit]\nWants=a.target\nAfter=a.target\n",
			},
			steps: []step{{start: "a.target"}},
			check: []string{"a.target", "b.target"},
			want:  []ActiveState{StateActive, StateActive},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			for n, content := range c.units {
				h.install(n, content)
			}
			tm := h.manager()
			for _, s := range c.steps {
				var err error
				if s.start != "" {
					err = tm.start(s.start)
				} else {
					err = tm.stop(s.stop)
				}
				switch {
				case s.wantErr == "" && err != nil:
					t.Fatalf("%+v: %v", s, err)
				case s.wantErr != "" && (err == nil || !strings.Contains(err.Error(), s.wantErr)):
					t.Fatalf("%+v: error %v, want one containing %q", s, err, s.wantErr)
				}
			}
			if got := tm.actives(c.check...); !slices.Equal(got, c.want) {
				t.Errorf("states of %v = %v, want %v", c.check, got, c.want)
			}
		})
	}
}

func TestJobOrdering(t *testing.T) {
	h := newHarness(t)
	h.install("a.target", "[Unit]\nAfter=b.target\n")
	h.install("b.target", "")
	h.install("c.target", "[Unit]\nBefore=a.target\n")
	tm := h.manager()
	a, b, c := tm.name("a.target"), tm.name("b.target"), tm.name("c.target")
	cases := []struct {
		kind  Job
		ready map[unit.Name]bool
	}{
		{JobStart, map[unit.Name]bool{a: false, b: true, c: true}},
		{JobStop, map[unit.Name]bool{a: true, b: false, c: false}},
	}
	for _, tc := range cases {
		tm.do(func(m *Manager) {
			for _, n := range []unit.Name{a, b, c} {
				m.addJob(n, tc.kind, false, nil)
			}
			for n, want := range tc.ready {
				if got := m.jobReady(n, m.jobs[n]); got != want {
					t.Errorf("%s job of %s ready = %v, want %v", tc.kind, n, got, want)
				}
			}
			clear(m.jobs)
		})
	}
}

func TestTimerScheduling(t *testing.T) {
	h := newHarness(t)
	h.install("tick.timer", "[Timer]\nOnActiveSec=10s\nOnUnitActiveSec=1min\nOnCalendar=daily\nPersistent=yes\nUnit=work.target\n")
	h.install("work.target", "")
	h.install("jitter.timer", "[Timer]\nOnActiveSec=1min\nRandomizedDelaySec=1h\nUnit=work.target\n")
	h.install("once.timer", "[Timer]\nOnActiveSec=5s\nRemainAfterElapse=no\nUnit=work.target\n")
	tm := h.manager()
	for _, n := range []string{"tick.timer", "jitter.timer", "once.timer"} {
		if err := tm.start(n); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		advance  time.Duration
		timer    string
		active   ActiveState
		sub      SubState
		next     time.Time
		last     time.Time
		workIsUp bool
	}{
		{0, "tick.timer", StateActive, SubWaiting, epoch.Add(10 * time.Second), time.Time{}, false},
		{0, "jitter.timer", StateActive, SubWaiting, epoch.Add(time.Minute + fixedRandomization), time.Time{}, false},
		{5 * time.Second, "once.timer", StateInactive, SubDead, time.Time{}, time.Time{}, true},
		{5 * time.Second, "tick.timer", StateActive, SubWaiting, epoch.Add(5*time.Second + time.Minute), epoch.Add(10 * time.Second), true},
		{time.Hour, "tick.timer", StateActive, SubWaiting, time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC), epoch.Add(5*time.Second + time.Minute), true},
		{0, "jitter.timer", StateActive, SubElapsed, time.Time{}, epoch.Add(time.Minute + fixedRandomization), true},
	}
	for i, s := range steps {
		tm.clock.advance(s.advance)
		st := tm.state(s.timer)
		if st.Active != s.active || st.Sub != s.sub || !st.NextElapse.Equal(s.next) || !st.LastTrigger.Equal(s.last) {
			t.Errorf("step %d, %s: %s/%s next %v last %v; want %s/%s next %v last %v", i, s.timer, st.Active, st.Sub, st.NextElapse, st.LastTrigger, s.active, s.sub, s.next, s.last)
		}
		if up := tm.state("work.target").Active == StateActive; up != s.workIsUp {
			t.Errorf("step %d: work.target active = %v, want %v", i, up, s.workIsUp)
		}
	}
	stamp, err := os.ReadFile(filepath.Join(h.layout.StampDir(), "tick.timer"))
	if err != nil || strings.TrimSpace(string(stamp)) != epoch.Add(5*time.Second+time.Minute).Format(time.RFC3339Nano) {
		t.Errorf("persistent stamp = %q, %v", stamp, err)
	}
	if err := tm.stop("tick.timer"); err != nil {
		t.Fatal(err)
	}
	if st := tm.state("tick.timer"); st.Active != StateInactive || !st.NextElapse.IsZero() {
		t.Errorf("stopped timer = %+v", st)
	}
	tm.clock.advance(24 * time.Hour)
	if err := tm.start("tick.timer"); err != nil {
		t.Fatal(err)
	}
	tm.clock.advance(0)
	if st := tm.state("tick.timer"); !st.LastTrigger.Equal(tm.clock.Now()) {
		t.Errorf("a persistent timer that missed an elapse did not catch up at once: %+v", st)
	}
}

func TestTimerWakesAtMostAMinuteApart(t *testing.T) {
	h := newHarness(t)
	h.install("far.timer", "[Timer]\nOnCalendar=yearly\nUnit=work.target\n")
	h.install("work.target", "")
	tm := h.manager()
	if err := tm.start("far.timer"); err != nil {
		t.Fatal(err)
	}
	tm.clock.advance(3*time.Minute + time.Second)
	if n := tm.clock.pending(); n != 1 {
		t.Errorf("%d timers pending after re-arming, want 1", n)
	}
	if st := tm.state("far.timer"); !st.LastTrigger.IsZero() || st.NextElapse.Year() != 2027 {
		t.Errorf("far.timer = %+v", st)
	}
}

func TestStartLimit(t *testing.T) {
	cases := []struct {
		limit  unit.StartLimit
		starts []time.Duration
		want   []bool
	}{
		{unit.StartLimit{Interval: 10 * time.Second, Burst: 3}, []time.Duration{0, 1, 2, 3}, []bool{true, true, true, false}},
		{unit.StartLimit{Interval: 10 * time.Second, Burst: 3}, []time.Duration{0, 1, 2, 11}, []bool{true, true, true, true}},
		{unit.StartLimit{Interval: 10 * time.Second, Burst: 2}, []time.Duration{0, 5, 9, 15, 16, 17}, []bool{true, true, false, true, true, false}},
		{unit.StartLimit{Interval: 0, Burst: 1}, []time.Duration{0, 0, 0}, []bool{true, true, true}},
		{unit.StartLimit{Interval: time.Second, Burst: 0}, []time.Duration{0, 0}, []bool{true, true}},
	}
	for _, c := range cases {
		clock := &fakeClock{now: epoch}
		m := &Manager{fx: effects{clock: clock}}
		st := &state{u: &unit.Unit{StartLimit: c.limit}}
		var got []bool
		for _, at := range c.starts {
			clock.now = epoch.Add(at * time.Second)
			got = append(got, m.withinStartLimit(st))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%+v starting at %v = %v, want %v", c.limit, c.starts, got, c.want)
		}
		if len(st.starts) > max(c.limit.Burst, 0) {
			t.Errorf("%+v kept %d start times, more than the burst", c.limit, len(st.starts))
		}
	}
}

func TestRestartUntilStartLimit(t *testing.T) {
	h := newHarness(t)
	h.install("flaky.service", "[Unit]\nStartLimitIntervalSec=1min\nStartLimitBurst=3\n[Service]\nExecStart=/bin/sh -c 'echo run >> %h/runs; exit 3'\nRestart=on-failure\nRestartSec=5s\n")
	tm := h.manager()
	waitSub := func(want SubState) UnitStatus {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			st := tm.state("flaky.service")
			if st.Sub == want {
				return st
			}
			if time.Now().After(deadline) {
				t.Fatalf("flaky.service never reached %s: %+v", want, st)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	tm.do(func(m *Manager) { m.enqueueStart(tm.name("flaky.service"), nil) })
	for range 2 {
		if st := waitSub(SubAutoRestart); st.Result != ResultExitCode {
			t.Errorf("result before restart = %s", st.Result)
		}
		tm.clock.advance(5 * time.Second)
	}
	waitSub(SubAutoRestart)
	tm.clock.advance(5 * time.Second)
	if st := waitSub(SubFailed); st.Result != ResultStartLimitHit {
		t.Errorf("result = %s, want %s", st.Result, ResultStartLimitHit)
	}
	runs, err := os.ReadFile(h.file("runs"))
	if err != nil || strings.Count(string(runs), "run") != 3 {
		t.Errorf("runs = %q, %v; want 3", runs, err)
	}
}

func TestListenNetworks(t *testing.T) {
	dir := t.TempDir()
	cfg := &unit.SocketConfig{SocketMode: 0o600, DirectoryMode: 0o700}
	cases := []unit.Listen{
		{Network: unit.NetworkUnixStream, Address: filepath.Join(dir, "a", "stream")},
		{Network: unit.NetworkUnixDatagram, Address: filepath.Join(dir, "dgram")},
		{Network: unit.NetworkUnixSeqPacket, Address: filepath.Join(dir, "seq")},
		{Network: unit.NetworkTCP, Address: "127.0.0.1:0"},
		{Network: unit.NetworkUDP, Address: "127.0.0.1:0"},
	}
	for _, spec := range cases {
		l, err := listenOne(spec, cfg)
		if spec.Network == unit.NetworkUnixSeqPacket && runtime.GOOS == "darwin" {
			if !errors.Is(err, syscall.EPROTONOSUPPORT) {
				t.Errorf("%s %s on darwin: %v, want %v", spec.Network, spec, err, syscall.EPROTONOSUPPORT)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %s: %v", spec.Network, spec, err)
			continue
		}
		if spec.Network.Unix() {
			info, err := os.Stat(spec.Address)
			if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 {
				t.Errorf("%s: socket file %v, %v", spec, info, err)
			}
		}
		if err := l.file.Close(); err != nil {
			t.Error(err)
		}
		if err := l.closer.Close(); err != nil {
			t.Error(err)
		}
	}
	stale := cases[0]
	if _, err := listenOne(stale, cfg); err != nil {
		t.Errorf("relistening on a stale socket file: %v", err)
	}
	if _, err := listenOne(unit.Listen{Network: unit.NetworkTCP, Address: "256.0.0.1:1"}, cfg); err == nil {
		t.Error("listening on an invalid address succeeded")
	}
}

func TestSystemState(t *testing.T) {
	cases := []struct {
		statuses []UnitStatus
		want     SystemState
	}{
		{nil, SystemRunning},
		{[]UnitStatus{{Active: StateActive}, {Active: StateInactive}}, SystemRunning},
		{[]UnitStatus{{Active: StateActive}, {Active: StateActivating, Job: JobStart}}, SystemStarting},
		{[]UnitStatus{{Active: StateActivating, Job: JobStart}, {Active: StateFailed}}, SystemDegraded},
		{[]UnitStatus{{Active: StateInactive, LoadError: "bad"}}, SystemDegraded},
	}
	for _, c := range cases {
		if got := SystemStateOf(c.statuses); got != c.want {
			t.Errorf("SystemStateOf(%+v) = %s, want %s", c.statuses, got, c.want)
		}
	}
	for state, up := range map[ActiveState]bool{StateActive: true, StateReloading: true, StateActivating: false, StateDeactivating: false, StateInactive: false, StateFailed: false} {
		if state.Up() != up {
			t.Errorf("%s.Up() = %v", state, !up)
		}
	}
}

func TestFixedDelay(t *testing.T) {
	limit := time.Hour
	a := fixedDelay("a.timer", limit, "phone", 1000)
	if a != fixedDelay("a.timer", limit, "phone", 1000) {
		t.Error("the fixed delay is not stable")
	}
	cases := []struct {
		name, host string
		uid        int
	}{{"b.timer", "phone", 1000}, {"a.timer", "tablet", 1000}, {"a.timer", "phone", 1001}}
	for _, c := range cases {
		if d := fixedDelay(c.name, limit, c.host, c.uid); d == a || d < 0 || d >= limit {
			t.Errorf("fixedDelay(%+v) = %v, want a different delay within %v", c, d, limit)
		}
	}
	if d := fixedDelay("a.timer", 0, "phone", 1000); d != 0 {
		t.Errorf("fixedDelay without a limit = %v", d)
	}
}

func TestNotifyMessages(t *testing.T) {
	h := newHarness(t)
	h.install("n.target", "")
	tm := h.manager()
	var reloaded []error
	steps := []struct {
		msg    string
		active ActiveState
		sub    SubState
		status string
	}{
		{"STATUS=warming up\nignored line\nMAINPID=1", StateActive, SubRunning, "warming up"},
		{"RELOADING=1", StateReloading, SubReloadNotify, "warming up"},
		{"READY=1\nSTATUS=ready", StateActive, SubRunning, "ready"},
		{"ERRNO=5\nSTOPPING=1", StateActive, SubRunning, "errno 5"},
	}
	tm.do(func(m *Manager) {
		st := m.states[tm.name("n.target")]
		m.setState(st, StateActive, SubRunning)
		st.reloadWaiter = func(err error) { reloaded = append(reloaded, err) }
		for _, s := range steps {
			m.notified(st, s.msg)
			if st.active != s.active || st.sub != s.sub || st.statusText != s.status {
				t.Errorf("after %q: %s/%s %q; want %s/%s %q", s.msg, st.active, st.sub, st.statusText, s.active, s.sub, s.status)
			}
		}
	})
	if len(reloaded) != 1 || reloaded[0] != nil {
		t.Errorf("reload waiters = %v, want one success", reloaded)
	}
}

func TestReloadAndResetFailed(t *testing.T) {
	h := newHarness(t)
	h.install("r.service", "[Service]\nExecStart=sleep 3600\nExecReload=/bin/sh -c 'echo reloaded >> %h/reloads'\n")
	h.install("plain.service", "[Service]\nExecStart=sleep 3600\n")
	h.install("broken.target", "[Unit]\nAssertPathExists=/nonexistent/phix\n")
	tm := h.manager()
	reload := func(name string) error {
		errs := make(chan error, 1)
		tm.do(func(m *Manager) { m.reload(m.states[tm.name(name)], func(err error) { errs <- err }) })
		return <-errs
	}
	if err := reload("r.service"); err == nil || !strings.Contains(err.Error(), "cannot reload, the unit is inactive") {
		t.Errorf("reloading an inactive unit = %v", err)
	}
	for _, n := range []string{"r.service", "plain.service"} {
		if err := tm.start(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := reload("r.service"); err != nil {
		t.Fatal(err)
	}
	if st := tm.state("r.service"); st.Active != StateActive || st.Sub != SubRunning {
		t.Errorf("after reload: %+v", st)
	}
	if data, err := os.ReadFile(h.file("reloads")); err != nil || string(data) != "reloaded\n" {
		t.Errorf("ExecReload output = %q, %v", data, err)
	}
	if err := reload("plain.service"); err == nil || !strings.Contains(err.Error(), "does not support reload") {
		t.Errorf("reloading a unit without ExecReload = %v", err)
	}
	if err := tm.start("broken.target"); err == nil {
		t.Fatal("starting broken.target succeeded")
	}
	if st := tm.state("broken.target"); st.Active != StateFailed || st.Result != ResultAssert {
		t.Fatalf("broken.target = %+v", st)
	}
	tm.m.ask(func() Response { return tm.m.resetFailed([]string{"broken.target"}) })
	if st := tm.state("broken.target"); st.Active != StateInactive || st.Result != ResultNone {
		t.Errorf("after reset-failed: %+v", st)
	}
}

func TestServiceEnvironment(t *testing.T) {
	h := newHarness(t)
	host := h.layout.Host
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(host.EnvironmentDir(), "10-a"+unit.ConfSuffix), "FROM_D=d\nREF=${FROM_D}-x\n")
	write(filepath.Join(host.EnvironmentDir(), "ignored.txt"), "NOT=loaded\n")
	write(host.ManagerConfig(), "[Manager]\nDefaultEnvironment=FROM_CONF=c\n")
	write(filepath.Join(host.Home, "env"), "FROM_FILE=f\nDROP=me\n")
	h.install("e.service", "[Service]\nExecStart=/bin/true\nEnvironment=FROM_UNIT=u\nEnvironmentFile=%h/env\nEnvironmentFile=-%h/missing\nUnsetEnvironment=DROP\nStateDirectory=app\nCacheDirectory=one two\n")
	tm := h.manager()
	var env unit.Env
	var err error
	tm.do(func(m *Manager) {
		st := m.states[tm.name("e.service")]
		if env, err = m.serviceEnv(st); err == nil {
			st.env = env
			err = m.makeDirectories(st)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"FROM_D": "d", "REF": "d-x", "FROM_CONF": "c", "FROM_FILE": "f", "FROM_UNIT": "u",
		envHome: host.Home, envRuntimeDir: host.RuntimeDir, envUser: host.User,
		envStateDirs: filepath.Join(host.StateHome, "app"),
		envCacheDirs: filepath.Join(host.CacheHome, "one") + directoryListSep + filepath.Join(host.CacheHome, "two"),
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	for _, k := range []string{"NOT", "DROP"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s is set", k)
		}
	}
	if env[envInvocationID] == "" || env[envManagerPID] == "" {
		t.Errorf("invocation id %q, manager pid %q", env[envInvocationID], env[envManagerPID])
	}
	if info, err := os.Stat(filepath.Join(host.CacheHome, "two")); err != nil || !info.IsDir() {
		t.Errorf("CacheDirectory two: %v, %v", info, err)
	}
}
