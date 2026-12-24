package sops

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/stubbedev/phix/internal/agekey"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
	"github.com/stubbedev/phix/internal/usage"
)

const (
	firstKey  = "age1ph82fy2jgjsmcsaufsrlzsql65g0ca954elacmqlsesz9ladwd0sgxsxj8"
	secondKey = "age1grkukkq0j3sgj84suvxftywmlgltrncp577ekgua9yv3cfrrfvrq7rycsh"
	newKey    = "age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq"
	sshKey    = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMpnPU/pYuebNoM5q8NzBAD5uix+12UHsJJttjEFwA0e"
)

func recipients(t *testing.T, doc []byte) map[string]string {
	t.Helper()
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		t.Fatal(err)
	}
	lists, err := ageLists(&root)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, l := range lists {
		for _, n := range l.Content {
			out[n.Value] = strings.TrimSpace(strings.TrimPrefix(n.LineComment, "#"))
		}
	}
	return out
}

func TestAddRecipient(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("testdata", "sops.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	updated, added, err := AddRecipient(doc, newKey, "laptop")
	if err != nil || !added {
		t.Fatalf("AddRecipient: added=%v err=%v", added, err)
	}
	got := recipients(t, updated)
	if got[newKey] != "laptop" || len(got) != 3 {
		t.Fatalf("recipients = %v", got)
	}
	if _, ok := got[firstKey]; !ok {
		t.Fatalf("existing recipient lost: %v", got)
	}
	for _, kept := range []string{"# Per-machine age recipients.", "# Host key (/etc/ssh/ssh_host_ed25519_key)", "# Every file under secrets/"} {
		if !strings.Contains(string(updated), kept) {
			t.Errorf("comment %q lost:\n%s", kept, updated)
		}
	}
	if !strings.Contains(string(updated), "\n  - path_regex: secrets/[^/]+$\n    key_groups:\n      - age:\n") {
		t.Errorf("layout changed:\n%s", updated)
	}

	again, added, err := AddRecipient(updated, newKey, "other")
	if err != nil || added || again != nil {
		t.Fatalf("re-adding: added=%v err=%v", added, err)
	}
	if _, added, _ := AddRecipient(doc, secondKey, "x"); added {
		t.Fatal("existing recipient added twice")
	}
}

func TestAddRecipientEveryList(t *testing.T) {
	doc := []byte("creation_rules:\n  - key_groups:\n      - age:\n          - a\n      - age:\n          - b\n  - path_regex: x\n    key_groups:\n      - age: []\n")
	updated, added, err := AddRecipient(doc, "c", "n")
	if err != nil || !added {
		t.Fatal(added, err)
	}
	if strings.Count(string(updated), "- c # n\n") != 3 {
		t.Fatalf("not appended to every list:\n%s", updated)
	}
}

func TestAddRecipientRejectsMalformed(t *testing.T) {
	for _, doc := range []string{"", "foo: bar\n", "creation_rules: x\n", "creation_rules:\n  - key_groups: x\n", "creation_rules:\n  - path_regex: x\n", ":\n- ["} {
		if _, _, err := AddRecipient([]byte(doc), "k", "n"); err == nil {
			t.Errorf("AddRecipient accepted %q", doc)
		}
	}
}

func TestParsePipedValue(t *testing.T) {
	v, err := ParsePipedValue([]byte("hunter2\n\n"))
	if err != nil || string(v) != "hunter2" {
		t.Fatalf("ParsePipedValue = %q, %v", v, err)
	}
	if v, err := ParsePipedValue([]byte("a\nb\n")); err != nil || string(v) != "a\nb" {
		t.Fatalf("multi-line = %q, %v", v, err)
	}
	for _, bad := range []string{"", "\n\n", "a\x00b"} {
		if _, err := ParsePipedValue([]byte(bad)); err == nil {
			t.Errorf("ParsePipedValue(%q) succeeded", bad)
		}
	}
}

func TestParseTrustArgs(t *testing.T) {
	cases := []struct {
		args  []string
		stdin string
		tty   bool
		want  []NamedRecipient
	}{
		{[]string{"n", newKey}, "", true, []NamedRecipient{{Name: "n", Recipient: newKey}}},
		{[]string{newKey}, "", true, []NamedRecipient{{Recipient: newKey}}},
		{[]string{strings.ToUpper(newKey)}, "", true, []NamedRecipient{{Recipient: newKey}}},
		{nil, "host " + newKey + "\n\nother " + firstKey + "\n", false, []NamedRecipient{{Name: "host", Recipient: newKey}, {Name: "other", Recipient: firstKey}}},
		{nil, newKey, false, []NamedRecipient{{Recipient: newKey}}},
		{[]string{"n", sshKey + " me@host"}, "", true, []NamedRecipient{{Name: "n", Recipient: sshKey}}},
		{append([]string{"n"}, strings.Fields(sshKey+" me@host")...), "", true, []NamedRecipient{{Name: "n", Recipient: sshKey}}},
		{strings.Fields(sshKey + " me@host"), "", true, []NamedRecipient{{Recipient: sshKey}}},
		{nil, "host " + sshKey + " me@host\n", false, []NamedRecipient{{Name: "host", Recipient: sshKey}}},
		{nil, sshKey + "\n", false, []NamedRecipient{{Recipient: sshKey}}},
	}
	for _, c := range cases {
		got, err := ParseTrustArgs(c.args, strings.NewReader(c.stdin), c.tty)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("ParseTrustArgs(%v, %q) = %+v, %v; want %+v", c.args, c.stdin, got, err, c.want)
		}
	}
	for _, c := range []struct {
		args  []string
		stdin string
		tty   bool
	}{
		{nil, "", true},
		{nil, "\n", false},
		{[]string{"k"}, "", true},
		{[]string{"n", "k"}, "", true},
		{[]string{"a", "b", "c"}, "", true},
		{[]string{"n", "ssh-rsa", "AAAAB3NzaC1yc2EAAAADAQABAAABAQC"}, "", true},
		{nil, "host not-a-key\n", false},
		{nil, "host " + newKey + "\nnot-a-key\n", false},
	} {
		if _, err := ParseTrustArgs(c.args, strings.NewReader(c.stdin), c.tty); !usage.Is(err) {
			t.Errorf("ParseTrustArgs(%v, %q, tty=%v) = %v, want a usage error", c.args, c.stdin, c.tty, err)
		}
	}
}

func TestAutoName(t *testing.T) {
	local := []NamedRecipient{{Name: "desktop", Recipient: firstKey}, {Name: "desktop-host", Recipient: secondKey}}
	for _, own := range local {
		if got := AutoName(own.Recipient, local); got != own.Name {
			t.Fatalf("own key %q named %q, want %q", own.Recipient, got, own.Name)
		}
	}
	if got := AutoName(newKey, local); got != newKey[len(newKey)-8:] {
		t.Fatalf("foreign key named %q", got)
	}
	if got := AutoName(firstKey, nil); got != firstKey[len(firstKey)-8:] {
		t.Fatalf("key named %q without a local key", got)
	}
}

func TestValidateNames(t *testing.T) {
	for _, ok := range []string{"token", "github-token", "a.b_c", "0x"} {
		if err := ValidateSecretName(ok); err != nil {
			t.Errorf("ValidateSecretName(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "../escape", "/etc/escape", ".hidden", "sub/dir", "-flag"} {
		if err := ValidateSecretName(bad); !usage.Is(err) {
			t.Errorf("ValidateSecretName(%q) = %v, want a usage error", bad, err)
		}
	}
	if err := ValidateTrustName("bad name"); !usage.Is(err) {
		t.Errorf("ValidateTrustName accepted a space: %v", err)
	}
}

func TestResolveSecret(t *testing.T) {
	flake := t.TempDir()
	secrets := filepath.Join(flake, SecretsDir)
	for _, name := range []string{"token", "ssh.yaml", "aws.json", "aws.ini"} {
		if err := os.MkdirAll(secrets, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secrets, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := Store{Flake: flake, Runner: proc.RunnerFunc(proc.Run)}
	cases := map[string]string{"token": "token", "ssh": "ssh.yaml", "new": "new", "ssh.yaml": "ssh.yaml"}
	for in, want := range cases {
		got, err := s.ResolveSecret(in)
		if err != nil || got != filepath.Join(secrets, want) {
			t.Errorf("ResolveSecret(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := s.ResolveSecret("aws"); !usage.Is(err) || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ResolveSecret(aws) = %v", err)
	}
	names, err := s.SecretNames()
	if err != nil || strings.Join(names, ",") != "aws.ini,aws.json,ssh.yaml,token" {
		t.Errorf("SecretNames = %v, %v", names, err)
	}
}

const fakeSops = `#!/bin/sh
for path; do :; done
case " $* " in
  *" --decrypt --input-type binary --output-type binary "*)
    [ "$(basename "$path")" = broken ] && { echo "MAC mismatch" >&2; exit 1; }
    sed 's/^enc://' "$path"; echo ;;
  *" --encrypt --input-type binary --output-type binary --filename-override "*" /dev/stdin "*)
    value=$(cat)
    [ "$value" = fail ] && { echo "no recipients" >&2; exit 1; }
    printf 'enc:%s' "$value" ;;
  *" --rotate -i --input-type binary --output-type binary "*) printf '+rotated' >> "$path" ;;
  *" updatekeys --yes --input-type binary "*)
    [ "$(basename "$path")" = broken ] && exit 1
    printf '+rewrapped' >> "$path" ;;
  *" --input-type binary --output-type binary "*) printf '+edited' >> "$path" ;;
  *) echo "unexpected sops call: $*" >&2; exit 1 ;;
esac
`

func trustFixture(t *testing.T, secrets ...string) (Store, map[string][]byte) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, command), []byte(fakeSops), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	flake := t.TempDir()
	if err := os.Mkdir(filepath.Join(flake, SecretsDir), 0o755); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join("testdata", "sops.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{filepath.Join(flake, ConfigFile): config}
	for _, name := range secrets {
		files[filepath.Join(flake, SecretsDir, name)] = []byte("ciphertext of " + name)
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	console := ui.Console{Stdout: &buf, Stderr: &buf, OutStyle: ui.NewStyle(false, nil), ErrStyle: ui.NewStyle(false, nil)}
	return Store{Flake: flake, Console: console, Runner: proc.RunnerFunc(proc.Run)}, files
}

func TestTrustRewrapsEverySecretAsBinary(t *testing.T) {
	s, files := trustFixture(t, "token", "vpn.env", "mcp.json")
	if err := s.Trust(context.Background(), []NamedRecipient{{Name: "laptop", Recipient: newKey}}); err != nil {
		t.Fatal(err)
	}
	for path, before := range files {
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if path == s.configPath() {
			if recipients(t, after)[newKey] != "laptop" {
				t.Errorf("recipient not added:\n%s", after)
			}
			continue
		}
		if string(after) != string(before)+"+rewrapped" {
			t.Errorf("%s = %q, want it re-wrapped", path, after)
		}
	}
}

func TestTrustSeveralRewrapsOnce(t *testing.T) {
	s, files := trustFixture(t, "token")
	batch := []NamedRecipient{{Name: "laptop", Recipient: newKey}, {Name: "known", Recipient: firstKey}, {Name: "laptop-host", Recipient: sshKey}}
	if err := s.Trust(context.Background(), batch); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(s.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if got := recipients(t, config); got[newKey] != "laptop" || got[sshKey] != "laptop-host" || got[firstKey] == "known" {
		t.Fatalf("recipients = %v", got)
	}
	token := filepath.Join(s.secretsDir(), "token")
	after, err := os.ReadFile(token)
	if err != nil || string(after) != string(files[token])+"+rewrapped" {
		t.Fatalf("token = %q, %v; want it re-wrapped once", after, err)
	}
}

func TestReadRecipient(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key.pub")
	for _, c := range []struct {
		content string
		want    agekey.Recipient
	}{
		{newKey + "\n", newKey},
		{newKey + "\n" + firstKey + "\n", ""},
		{"", ""},
	} {
		if err := os.WriteFile(path, []byte(c.content), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := ReadRecipient(path)
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("ReadRecipient(%q) = %q, %v; want %q", c.content, got, err, c.want)
		}
	}
	if _, err := ReadRecipient(filepath.Join(dir, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadRecipient(absent) = %v", err)
	}
}

func TestTrustFailureRestoresConfigAndSecrets(t *testing.T) {
	s, files := trustFixture(t, "a", "broken", "c")
	if err := s.Trust(context.Background(), []NamedRecipient{{Name: "laptop", Recipient: newKey}}); err == nil {
		t.Fatal("Trust succeeded although re-wrapping secrets/broken failed")
	}
	for path, before := range files {
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before) {
			t.Errorf("%s not restored: %q", path, after)
		}
	}
}

func TestSetThenDecrypt(t *testing.T) {
	s, _ := trustFixture(t)
	path := filepath.Join(s.secretsDir(), "token")
	if err := s.Set(context.Background(), path, []byte("hunter2")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != secretPerm {
		t.Fatalf("stat after Set = %v, %v", info, err)
	}
	got, err := s.Decrypt(context.Background(), "token")
	if err != nil || string(got) != "hunter2" {
		t.Fatalf("Decrypt = %q, %v", got, err)
	}
}

func TestSetFailureKeepsTheOldSecret(t *testing.T) {
	s, files := trustFixture(t, "token")
	path := filepath.Join(s.secretsDir(), "token")
	err := s.Set(context.Background(), path, []byte("fail"))
	if err == nil || !strings.Contains(err.Error(), "no recipients") {
		t.Fatalf("Set = %v, want the sops error", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(after, files[path]) {
		t.Fatalf("failed Set changed the secret to %q", after)
	}
	if entries, _ := os.ReadDir(s.secretsDir()); len(entries) != 1 {
		t.Fatalf("failed Set left files behind: %v", entries)
	}
}

func TestDecryptErrors(t *testing.T) {
	s, _ := trustFixture(t, "broken", "aws.ini", "aws.json")
	cases := []struct {
		name  string
		check func(error) bool
	}{
		{"missing", func(err error) bool {
			var missing *MissingSecretError
			return errors.As(err, &missing) && err.Error() == SecretsDir+"/missing is missing"
		}},
		{"broken", func(err error) bool { return strings.Contains(err.Error(), "MAC mismatch") }},
		{"aws", usage.Is},
		{"../escape", usage.Is},
	}
	for _, c := range cases {
		if _, err := s.Decrypt(context.Background(), c.name); err == nil || !c.check(err) {
			t.Errorf("Decrypt(%q) = %v", c.name, err)
		}
	}
}

func TestEditAndRotateRunSopsInPlace(t *testing.T) {
	s, files := trustFixture(t, "token")
	path := filepath.Join(s.secretsDir(), "token")
	if err := s.Edit(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	if err := s.Rotate(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(files[path])+"+edited+rotated" {
		t.Fatalf("secret = %q", after)
	}
	for _, bad := range []string{s.secretsDir(), filepath.Join(s.secretsDir(), "absent")} {
		if err := s.Rotate(context.Background(), bad); err == nil {
			t.Errorf("Rotate(%s) succeeded", bad)
		}
	}
}

func TestRecipientsFromSSHPublicKey(t *testing.T) {
	const age = "age1q7qg72qkg7yhud8nf9g5tfc5ryg56cvwjdvyga48y4hgh5te79kqmrcwtg"
	pub := filepath.Join(t.TempDir(), "id_ed25519.pub")
	if err := os.WriteFile(pub, []byte(sshKey+" me@host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := AgePubkey(pub)
	if err != nil || got != age {
		t.Fatalf("AgePubkey = %q, %v", got, err)
	}
	local, err := LocalRecipients(pub)
	if err != nil || !slices.Equal(local, []agekey.Recipient{age, sshKey}) {
		t.Fatalf("LocalRecipients = %q, %v", local, err)
	}
	notSSH := filepath.Join(t.TempDir(), "rsa.pub")
	if err := os.WriteFile(notSSH, []byte("ssh-rsa AAAA x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(t.TempDir(), "absent.pub"), notSSH} {
		if _, err := AgePubkey(path); err == nil {
			t.Errorf("AgePubkey(%s) succeeded", path)
		}
		if _, err := LocalRecipients(path); err == nil {
			t.Errorf("LocalRecipients(%s) succeeded", path)
		}
	}
}
