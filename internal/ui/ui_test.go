package ui

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/stubbedev/phix/internal/proc"
)

func TestPaint(t *testing.T) {
	if got := (Style{}).Paint("x", Bold, Red); got != "x" {
		t.Fatalf("plain Paint = %q", got)
	}
	if got := NewStyle(true, nil).Paint("x", Bold, Red); got != CSI+string(Bold)+";"+string(Red)+"mx"+reset {
		t.Fatalf("colored Paint = %q", got)
	}
	if got := NewStyle(true, nil).Paint("", Bold); got != "" {
		t.Fatalf("empty Paint = %q", got)
	}
}

func TestWidthAndTruncate(t *testing.T) {
	st := NewStyle(true, nil)
	styled := st.Paint("héllo", Green) + " " + st.Paint("wörld", Red)
	if Width(styled) != 11 || Strip(styled) != "héllo wörld" {
		t.Fatalf("Width = %d, Strip = %q", Width(styled), Strip(styled))
	}
	if got := Truncate(styled, 7); Strip(got) != "héllo …" || got[len(got)-len(reset):] != reset {
		t.Fatalf("Truncate = %q", got)
	}
	if got := Truncate("short", 10); got != "short" {
		t.Fatalf("Truncate kept-width = %q", got)
	}
	if got := Truncate("abc", 0); got != "" {
		t.Fatalf("Truncate(0) = %q", got)
	}
}

func TestBytes(t *testing.T) {
	cases := map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.50 KiB", -3 << 20: "-3.00 MiB", 5 << 30: "5.00 GiB"}
	for in, want := range cases {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestByteProgress(t *testing.T) {
	cases := []struct {
		done, total int64
		want        string
	}{
		{0, 0, "0 / 0 B"},
		{512, 1000, "512 / 1000 B"},
		{512, 2048, "0.5 / 2.0 KiB"},
		{12 << 20, 50 << 20, "12.0 / 50.0 MiB"},
		{300 << 20, 3 << 30, "0.3 / 3.0 GiB"},
	}
	for _, c := range cases {
		if got := ByteProgress(c.done, c.total); got != c.want {
			t.Errorf("ByteProgress(%d, %d) = %q, want %q", c.done, c.total, got, c.want)
		}
	}
}

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestDetect(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "notatty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if DetectColor(f, env(nil)) {
		t.Fatal("color on for a regular file")
	}
	if !DetectColor(f, env(map[string]string{EnvForceColor: "1"})) {
		t.Fatal(EnvForceColor + " ignored")
	}
	if DetectColor(f, env(map[string]string{EnvForceColor: "1", EnvNoColor: "1"})) {
		t.Fatal(EnvNoColor + " does not win")
	}
}

func TestIconsDoNotDependOnTheTerminal(t *testing.T) {
	for _, vars := range []map[string]string{
		nil,
		{EnvTerm: "xterm-ghostty", "TERM_PROGRAM": "ghostty"},
		{EnvTerm: "xterm-kitty"},
		{EnvTerm: "tmux-256color", "TERM_PROGRAM": "tmux"},
		{EnvTerm: "alacritty"},
	} {
		icons, err := DetectIcons(env(vars))
		if err != nil || icons != &Unicode {
			t.Fatalf("%v picked %v (%v), want the portable icons", vars, icons, err)
		}
	}
}

func TestNerdFontsOptsIntoNerdIcons(t *testing.T) {
	for value, want := range map[string]*Icons{"1": &Nerd, "yes": &Nerd, "0": &Unicode, "no": &Unicode} {
		icons, err := DetectIcons(env(map[string]string{EnvNerdFonts: value, EnvTerm: "xterm-ghostty"}))
		if err != nil || icons != want {
			t.Fatalf(EnvNerdFonts+"=%s picked %v (%v)", value, icons, err)
		}
	}
	if _, err := DetectIcons(env(map[string]string{EnvNerdFonts: "maybe"})); err == nil {
		t.Fatal(EnvNerdFonts + "=maybe was accepted")
	}
}

func TestPortableIconsAvoidEmojiAndFontGaps(t *testing.T) {
	portable := map[rune]bool{}
	for _, r := range "><!■▸▹◆◇✓○✗+−↑↓◔Σ \u00a0" {
		portable[r] = true
	}
	v := reflect.ValueOf(Unicode)
	for i := range v.NumField() {
		for _, r := range v.Field(i).String() {
			if !portable[r] {
				t.Errorf("%s uses %q (U+%04X), which is emoji-capable or missing from common monospace fonts", v.Type().Field(i).Name, r, r)
			}
		}
	}
}

func TestPrinterAndTable(t *testing.T) {
	var out bytes.Buffer
	p := Printer{W: &out}
	p.Step("building %s", "x")
	p.Warn("careful")
	p.Done("ok")
	p.Error(errors.New("boom"))
	if want := "> building x\n! careful\n✓ ok\nerror: boom\n"; out.String() != want {
		t.Fatalf("printer output %q, want %q", out.String(), want)
	}

	out.Reset()
	st := NewStyle(true, nil)
	table := Table{Header: []string{"A", "Long header", "C"}, Rows: [][]string{{st.Paint("1", Green), "x", ""}, {"22", "y", "z"}}}
	if err := table.Render(&out, st); err != nil {
		t.Fatal(err)
	}
	if want := "A   Long header  C\n1   x\n22  y            z\n"; Strip(out.String()) != want {
		t.Fatalf("table:\n%q\nwant:\n%q", Strip(out.String()), want)
	}
	if err := (Table{Header: []string{"A"}, Rows: [][]string{{"1", "2"}}}).Render(&out, st); err == nil {
		t.Fatal("ragged table rendered")
	}
}

func TestGutter(t *testing.T) {
	var out bytes.Buffer
	g := Printer{W: &out}.Gutter(Notable)
	for _, chunk := range []string{"routine li", "ne\r\nwarning: x\n", "warning: x\n", "error: boom\n", "unit y failed\n", "tail"} {
		if _, err := g.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if want := "│ ! x\n│ ✗ boom\n│ unit y failed\n"; out.String() != want {
		t.Fatalf("gutter = %q, want %q", out.String(), want)
	}
	out.Reset()
	if err := g.ShowHidden(); err != nil {
		t.Fatal(err)
	}
	if want := "│ output:\n│ routine line\n│ tail\n"; out.String() != want {
		t.Fatalf("hidden lines = %q, want %q", out.String(), want)
	}

	out.Reset()
	st := NewStyle(true, nil)
	g = Printer{W: &out, Style: st}.Gutter(Verbosity(Notable, true))
	if _, err := g.Write([]byte("plain\nwarning: careful\n")); err != nil {
		t.Fatal(err)
	}
	bar := gutterBar(st)
	want := bar + st.Paint("plain", Faint) + "\n" + bar + st.Paint("!", Bold, Yellow) + " careful\n"
	if out.String() != want {
		t.Fatalf("verbose gutter = %q, want %q", out.String(), want)
	}
}

func TestRunIndentedShowsHiddenOutputOnFailure(t *testing.T) {
	var out bytes.Buffer
	c := Console{Stderr: &out}
	err := c.RunIndented(context.Background(), proc.Cmd{Argv: []string{"sh", "-c", "echo routine; echo warning: w; exit 3"}}, Notable)
	if code, ok := proc.ExitCode(err); !ok || code != 3 {
		t.Fatalf("err = %v", err)
	}
	if want := "│ ! w\n│ output:\n│ routine\n"; out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
	out.Reset()
	if err := c.RunIndented(context.Background(), proc.Cmd{Argv: []string{"sh", "-c", "echo routine"}}, Notable); err != nil || out.String() != "" {
		t.Fatalf("successful run printed %q, err %v", out.String(), err)
	}
}

func TestNerdIconsAreComplete(t *testing.T) {
	v := reflect.ValueOf(Nerd)
	for i := range v.NumField() {
		if v.Field(i).String() == "" {
			t.Errorf("Nerd.%s is empty", v.Type().Field(i).Name)
		}
	}
}

func TestGutterKeepsIndentationOfHiddenLines(t *testing.T) {
	var out bytes.Buffer
	g := Printer{W: &out}.Gutter(Notable)
	if _, err := g.Write([]byte("error: build failed\n       at /flake/x.nix:3:5\n")); err != nil {
		t.Fatal(err)
	}
	if err := g.ShowHidden(); err != nil {
		t.Fatal(err)
	}
	if want := "│        at /flake/x.nix:3:5\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("hidden line lost its indentation:\n%q", out.String())
	}
}
