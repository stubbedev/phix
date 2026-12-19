package unit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestApplyManagerConfig(t *testing.T) {
	env := Env{"KEEP": "1"}
	ignored, err := ApplyManagerConfig([]byte("[Manager]\nDefaultEnvironment=A=1 \"B=two words\"\nManagerEnvironment=C=3\nDefaultTimeoutStopSec=5s\n[Other]\nX=1\n"), env)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Env{"KEEP": "1", "A": "1", "B": "two words", "C": "3"}); !reflect.DeepEqual(env, want) {
		t.Errorf("env = %v, want %v", env, want)
	}
	if want := []string{"[Manager] DefaultTimeoutStopSec=", "[Other] X="}; !reflect.DeepEqual(ignored, want) {
		t.Errorf("ignored = %q, want %q", ignored, want)
	}
	if _, err := ApplyManagerConfig([]byte("[Manager]\nDefaultEnvironment=not-an-assignment\n"), Env{}); err == nil || !strings.Contains(err.Error(), "DefaultEnvironment") {
		t.Errorf("a bad DefaultEnvironment = %v, want an error naming it", err)
	}
}

func TestEnvRoundTrip(t *testing.T) {
	env := EnvFrom([]string{"B=2", "A=1=x", "=bad", "noequals", "C="})
	if want := (Env{"A": "1=x", "B": "2", "C": ""}); !reflect.DeepEqual(env, want) {
		t.Fatalf("EnvFrom = %v, want %v", env, want)
	}
	clone := env.Clone()
	clone.Apply([]Var{{"A", "changed"}, {"D", "4"}})
	if env["A"] != "1=x" || clone.Lookup("D") != "4" {
		t.Errorf("Clone shares storage: %v / %v", env, clone)
	}
	if got := clone.Environ(); !reflect.DeepEqual(got, []string{"A=changed", "B=2", "C=", "D=4"}) {
		t.Errorf("Environ = %q, want sorted NAME=VALUE pairs", got)
	}
}

func TestEnvironmentFileErrors(t *testing.T) {
	for _, bad := range []string{"no assignment\n", "1A=x\n", "A=\"open\n", "A=\"x\" trailing\n"} {
		if _, err := ParseEnvironmentFile([]byte(bad)); err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("ParseEnvironmentFile(%q) = %v, want an error naming line 1", bad, err)
		}
	}
	vars, err := ParseEnvironmentFile([]byte("; comment\nA='single quoted'\nB=\n"))
	if err != nil || !reflect.DeepEqual(vars, []Var{{"A", "single quoted"}, {"B", ""}}) {
		t.Errorf("ParseEnvironmentFile = %v, %v", vars, err)
	}
}

func TestExpandShellStyle(t *testing.T) {
	env := Env{"HOME": "/h", "EMPTY": ""}
	cases := map[string]string{
		"$HOME/x":            "/h/x",
		"${HOME}x":           "/hx",
		"${EMPTY:-fallback}": "fallback",
		"${HOME:-fallback}":  "/h",
		"${EMPTY:+set}":      "",
		"${HOME:+set}":       "set",
		"cost $5":            "cost $5",
		"trailing $":         "trailing $",
		"${unclosed":         "${unclosed",
		"$MISSING-":          "-",
		"plain":              "plain",
	}
	for in, want := range cases {
		if got := expandShellStyle(in, env); got != want {
			t.Errorf("expandShellStyle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCommandArgvExpansion(t *testing.T) {
	env := Env{"A": "x y", "B": "b"}
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"$A"}, []string{"x", "y"}},
		{[]string{"${A}"}, []string{"x y"}},
		{[]string{"pre${B}post", "$$B", "${bad name}", "$"}, []string{"prebpost", "$B", "${bad name}", "$"}},
		{[]string{"${unclosed", "$1"}, []string{"${unclosed", "$1"}},
	}
	for _, c := range cases {
		cmd := Command{Path: "/bin/x", Argv0: "x", Args: c.args, ExpandEnv: true}
		if got := cmd.Argv(env.Lookup)[1:]; !reflect.DeepEqual(got, c.want) {
			t.Errorf("Argv(%q) = %q, want %q", c.args, got, c.want)
		}
	}
	if got := (Command{Path: "/bin/x", Args: []string{"a", "b"}}).String(); got != "/bin/x a b" {
		t.Errorf("String = %q", got)
	}
}

func TestUnescape(t *testing.T) {
	cases := map[string]string{
		`\a\b\f\n\r\t\v\s`: "\a\b\f\n\r\t\v ",
		`\\\"\'\ \;\$`:     `\"' ;$`,
		`\x41\101\u00e9`:   "AAé",
		`\U0001F600`:       "\U0001F600",
	}
	for in, want := range cases {
		got, err := splitWords(in)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("splitWords(%q) = %q, %v; want [%q]", in, got, err, want)
		}
	}
	for _, bad := range []string{`\x4`, `\x00`, `\u12`, `\UFFFFFFFF`, `\xZZ`, `\uD800`} {
		if _, err := splitWords(bad); err == nil {
			t.Errorf("splitWords(%q) succeeded, want an error", bad)
		}
	}
}

func TestKindJSON(t *testing.T) {
	for _, k := range []Kind{Service, Timer, Target, Socket} {
		data, err := json.Marshal(k)
		if err != nil {
			t.Fatal(err)
		}
		var back Kind
		if err := json.Unmarshal(data, &back); err != nil || back != k {
			t.Errorf("%v round-tripped through %s to %v, %v", k, data, back, err)
		}
	}
	var k Kind
	if err := json.Unmarshal([]byte(`"widget"`), &k); err == nil {
		t.Error("unmarshalling an unknown kind succeeded")
	}
}

func TestConditionKinds(t *testing.T) {
	dir := t.TempDir()
	host := testHost(dir)
	file := filepath.Join(dir, "file")
	empty := filepath.Join(dir, "empty")
	exe := filepath.Join(dir, "exe")
	link := filepath.Join(dir, "link")
	sub := filepath.Join(dir, "sub")
	for path, content := range map[string]string{file: "x", empty: "", exe: "#!/bin/sh\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(exe, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		kind ConditionKind
		arg  string
		want bool
	}{
		{CondPathExists, file, true},
		{CondPathExists, filepath.Join(dir, "missing"), false},
		{CondPathExistsGlob, filepath.Join(dir, "f*"), true},
		{CondPathExistsGlob, filepath.Join(dir, "z*"), false},
		{CondPathIsDirectory, sub, true},
		{CondPathIsDirectory, file, false},
		{CondPathIsSymbolicLink, link, true},
		{CondPathIsSymbolicLink, file, false},
		{CondPathIsReadWrite, file, true},
		{CondPathIsReadWrite, sub, true},
		{CondPathIsReadWrite, filepath.Join(dir, "missing"), false},
		{CondFileNotEmpty, file, true},
		{CondFileNotEmpty, empty, false},
		{CondFileIsExecutable, exe, true},
		{CondFileIsExecutable, file, false},
		{CondDirectoryNotEmpty, dir, true},
		{CondDirectoryNotEmpty, sub, false},
		{CondEnvironment, "MODE", true},
		{CondEnvironment, "UNSET", false},
		{CondHost, "phone.*", true},
		{CondHost, "[", false},
		{CondUser, "nix-on-droid", true},
		{CondUser, "root", false},
	}
	for _, c := range cases {
		cond := Condition{Key: "Condition", Kind: c.kind, Arg: c.arg}
		if got := cond.holds(Env{"MODE": "phone"}, host); got != c.want {
			t.Errorf("kind %d %q holds = %v, want %v", c.kind, c.arg, got, c.want)
		}
	}
	ok, why := CheckConditions([]Condition{{Key: "ConditionPathExists", Kind: CondPathExists, Negate: true, Arg: file}}, Env{}, host)
	if ok || why != "ConditionPathExists=!"+file {
		t.Errorf("CheckConditions = %v, %q", ok, why)
	}
}
