package sops

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stubbedev/phix/internal/agekey"
	"github.com/stubbedev/phix/internal/atomicfile"
	"github.com/stubbedev/phix/internal/indent"
	"github.com/stubbedev/phix/internal/proc"
	"github.com/stubbedev/phix/internal/ui"
	"github.com/stubbedev/phix/internal/usage"
)

const (
	ConfigFile     = ".sops.yaml"
	SecretsDir     = "secrets"
	autoNameSuffix = 8
	secretPerm     = 0o644
	command        = "sops"
	flagConfig     = "--config"
	flagDecrypt    = "--decrypt"
	flagEncrypt    = "--encrypt"
	flagRotate     = "--rotate"
	flagInPlace    = "-i"
	flagInputType  = "--input-type"
	flagOutputType = "--output-type"
	flagFilename   = "--filename-override"
	formatBinary   = "binary"
	verbUpdateKeys = "updatekeys"
	flagYes        = "--yes"
	stdinPath      = "/dev/stdin"

	EnrollThroughOther = "phix whoami | ssh <machine> phix trust"
)

var (
	secretNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	TrustNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	binaryInput       = []string{flagInputType, formatBinary}
	binaryMode        = append(slices.Clone(binaryInput), flagOutputType, formatBinary)
)

type Store struct {
	Flake   string
	Console ui.Console
	Runner  proc.Runner
}

func (s Store) configPath() string { return filepath.Join(s.Flake, ConfigFile) }

func (s Store) secretsDir() string { return filepath.Join(s.Flake, SecretsDir) }

func (s Store) sops(args ...[]string) proc.Cmd {
	argv := []string{command, flagConfig, s.configPath()}
	for _, a := range args {
		argv = append(argv, a...)
	}
	return s.Console.Cmd(argv...)
}

func (s Store) runIndented(ctx context.Context, cmd proc.Cmd) error {
	return indent.Run(ctx, s.Runner, s.Console.Log(), cmd, sopsFormat)
}

func secretLabel(name string) string { return SecretsDir + "/" + name }

func ValidateSecretName(name string) error {
	if !secretNamePattern.MatchString(name) {
		return usage.Errorf("secret name %q must match %s (a file directly under %s/)", name, secretNamePattern, SecretsDir)
	}
	return nil
}

func (s Store) ResolveSecret(name string) (string, error) {
	if err := ValidateSecretName(name); err != nil {
		return "", err
	}
	path := filepath.Join(s.secretsDir(), name)
	if _, err := os.Lstat(path); err == nil {
		return path, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("looking up secret %s: %w", name, err)
	}
	hits, err := filepath.Glob(filepath.Join(s.secretsDir(), name+".*"))
	if err != nil {
		return "", fmt.Errorf("looking up secret %s: %w", name, err)
	}
	switch len(hits) {
	case 0:
		return path, nil
	case 1:
		return hits[0], nil
	}
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = filepath.Base(h)
	}
	return "", usage.Errorf("secret %q is ambiguous: %s", name, strings.Join(names, " "))
}

func (s Store) SecretNames() ([]string, error) {
	entries, err := os.ReadDir(s.secretsDir())
	if err != nil {
		return nil, fmt.Errorf("listing secrets: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

type MissingSecretError struct {
	Name string
}

func (e *MissingSecretError) Error() string { return secretLabel(e.Name) + " is missing" }

func (s Store) Decrypt(ctx context.Context, name string) ([]byte, error) {
	path, err := s.ResolveSecret(name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, &MissingSecretError{Name: name}
	} else if err != nil {
		return nil, fmt.Errorf("decrypting %s: %w", secretLabel(name), err)
	}
	out, err := proc.Output(ctx, proc.Quiet(s.Runner), s.sops([]string{flagDecrypt}, binaryMode, []string{path}))
	if err != nil {
		return nil, fmt.Errorf("decrypting %s: %w", secretLabel(name), err)
	}
	return bytes.TrimRight(out, "\n"), nil
}

func (s Store) Edit(ctx context.Context, path string) error {
	return s.Runner.Run(ctx, s.sops(binaryMode, []string{path}))
}

func (s Store) Set(ctx context.Context, path string, value []byte) error {
	cmd := s.sops([]string{flagEncrypt}, binaryMode, []string{flagFilename, path, stdinPath})
	cmd.Stdin = bytes.NewReader(value)
	return atomicfile.Replace(path, secretPerm, func(w io.Writer) error {
		cmd.Stdout = w
		if err := proc.Quiet(s.Runner).Run(ctx, cmd); err != nil {
			return fmt.Errorf("encrypting %s: %w", path, err)
		}
		return nil
	})
}

func (s Store) Rotate(ctx context.Context, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("rotating %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("rotating %s: not a regular file", path)
	}
	return s.runIndented(ctx, s.sops([]string{flagRotate, flagInPlace}, binaryMode, []string{path}))
}

func ParsePipedValue(data []byte) ([]byte, error) {
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, errors.New("value contains a NUL byte")
	}
	value := bytes.TrimRight(data, "\n")
	if len(value) == 0 {
		return nil, errors.New("refusing to write an empty value")
	}
	return value, nil
}

func AgePubkey(sshPublicKey string) (agekey.Recipient, error) {
	data, err := os.ReadFile(sshPublicKey)
	if err != nil {
		return "", fmt.Errorf("deriving an age pubkey: %w", err)
	}
	recipient, err := agekey.FromSSHPublicKey(data)
	if err != nil {
		return "", fmt.Errorf("deriving an age pubkey from %s: %w", sshPublicKey, err)
	}
	return recipient, nil
}

func LocalRecipients(sshPublicKey string) ([]agekey.Recipient, error) {
	data, err := os.ReadFile(sshPublicKey)
	if err != nil {
		return nil, fmt.Errorf("reading this host's recipients: %w", err)
	}
	derived, err := agekey.FromSSHPublicKey(data)
	if err != nil {
		return nil, fmt.Errorf("deriving an age pubkey from %s: %w", sshPublicKey, err)
	}
	native, err := agekey.ParseRecipient(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("reading %s as an ssh recipient: %w", sshPublicKey, err)
	}
	return []agekey.Recipient{derived, native}, nil
}

func ReadRecipient(path string) (agekey.Recipient, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading an age recipient: %w", err)
	}
	recipient, err := agekey.ParseRecipient(strings.TrimSpace(string(data)))
	if err != nil {
		return "", fmt.Errorf("reading an age recipient from %s: %w", path, err)
	}
	return recipient, nil
}

type NamedRecipient struct {
	Name      string
	Recipient agekey.Recipient
}

func (r NamedRecipient) String() string { return r.Name + " " + string(r.Recipient) }

func ParseTrustArgs(args []string, stdin io.Reader) ([]NamedRecipient, error) {
	if len(args) > 0 {
		recipient, err := parseTrustTokens(args)
		if err != nil {
			return nil, err
		}
		return []NamedRecipient{recipient}, nil
	}
	var recipients []NamedRecipient
	lines := bufio.NewScanner(stdin)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) == 0 {
			continue
		}
		recipient, err := parseTrustTokens(fields)
		if err != nil {
			return nil, err
		}
		recipients = append(recipients, recipient)
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("reading recipients from stdin: %w", err)
	}
	if len(recipients) == 0 {
		return nil, usage.Errorf("trust: empty stdin (expected '<name> <recipient>' or '<recipient>' lines)")
	}
	return recipients, nil
}

func parseTrustTokens(tokens []string) (NamedRecipient, error) {
	whole, err := agekey.ParseRecipient(strings.Join(tokens, " "))
	if err == nil {
		return NamedRecipient{Recipient: whole}, nil
	}
	if len(tokens) == 1 {
		return NamedRecipient{}, usage.Errorf("trust: %v", err)
	}
	recipient, err := agekey.ParseRecipient(strings.Join(tokens[1:], " "))
	if err != nil {
		return NamedRecipient{}, usage.Errorf("trust: %v", err)
	}
	return NamedRecipient{Name: tokens[0], Recipient: recipient}, nil
}

func AutoName(recipient agekey.Recipient, local []NamedRecipient) string {
	for _, own := range local {
		if own.Recipient == recipient {
			return own.Name
		}
	}
	if len(recipient) <= autoNameSuffix {
		return string(recipient)
	}
	return string(recipient[len(recipient)-autoNameSuffix:])
}

func ValidateTrustName(name string) error {
	if !TrustNamePattern.MatchString(name) {
		return usage.Errorf("trust: name %q must match %s", name, TrustNamePattern)
	}
	return nil
}

func (s Store) Trust(ctx context.Context, recipients []NamedRecipient) error {
	for _, r := range recipients {
		if err := ValidateTrustName(r.Name); err != nil {
			return err
		}
	}
	names, err := s.SecretNames()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("trust: %w", err)
	}
	paths := make([]string, 0, len(names)+1)
	paths = append(paths, s.configPath())
	for _, name := range names {
		paths = append(paths, filepath.Join(s.secretsDir(), name))
	}
	saved, err := snapshot(paths)
	if err != nil {
		return fmt.Errorf("trust: %w", err)
	}
	out := s.Console.Out()
	updated := saved[0].data
	added := make([]NamedRecipient, 0, len(recipients))
	for _, r := range recipients {
		doc, isNew, err := AddRecipient(updated, string(r.Recipient), r.Name)
		if err != nil {
			return fmt.Errorf("trust: adding %s to %s: %w", r.Recipient, s.configPath(), err)
		}
		if !isNew {
			out.Done("%s already present in %s", r.Recipient, ConfigFile)
			continue
		}
		updated = doc
		added = append(added, r)
	}
	if len(added) == 0 {
		return nil
	}
	if err := atomicfile.WriteKeepingMode(s.configPath(), updated); err != nil {
		return fmt.Errorf("trust: %w", err)
	}
	addedNames := make([]string, len(added))
	for i, r := range added {
		addedNames[i] = r.Name
		out.Done("Added %s → %s to %s", out.Style.Paint(r.Name, ui.Bold), r.Recipient, ConfigFile)
	}

	if err := s.rewrap(ctx, saved[1:]); err != nil {
		if restoreErr := restore(saved); restoreErr != nil {
			return fmt.Errorf("trust: %w; rolling back also failed: %w", err, restoreErr)
		}
		s.Console.Log().Warn("trust: rolled back %s and %s/", ConfigFile, SecretsDir)
		s.Console.Log().Warn("trust: only a machine that can decrypt %s/ can re-wrap it; to enroll this one through such a machine: %s", SecretsDir, EnrollThroughOther)
		return fmt.Errorf("trust: %w", err)
	}

	trusted := strings.Join(addedNames, ", ")
	out.Done("Trusted %s across %d secret file(s)", out.Style.Paint(trusted, ui.Bold), len(names))
	shell := func(format string, args ...any) string { return out.Style.Paint(fmt.Sprintf(format, args...), ui.Cyan) }
	fmt.Fprintf(out.W, "  %s  %s\n", out.Style.Paint("Review:", ui.Bold), shell("git -C %q diff -- %s %s/", s.Flake, ConfigFile, SecretsDir))
	fmt.Fprintf(out.W, "  %s  %s\n", out.Style.Paint("Commit:", ui.Bold), shell("git -C %q add %s %s/ && \\", s.Flake, ConfigFile, SecretsDir))
	fmt.Fprintf(out.W, "           %s\n", shell("git -C %q commit -m \"trust: add %s age recipient\"", s.Flake, trusted))
	return nil
}

type savedFile struct {
	path string
	data []byte
}

func snapshot(paths []string) ([]savedFile, error) {
	saved := make([]savedFile, len(paths))
	for i, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		saved[i] = savedFile{path: path, data: data}
	}
	return saved, nil
}

func restore(saved []savedFile) error {
	var errs []error
	for _, f := range saved {
		if err := atomicfile.WriteKeepingMode(f.path, f.data); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s Store) rewrap(ctx context.Context, secrets []savedFile) error {
	for _, f := range secrets {
		s.Console.Out().Step("Re-wrapping %s", filepath.Base(f.path))
		if err := s.runIndented(ctx, s.sops([]string{verbUpdateKeys, flagYes}, binaryInput, []string{f.path})); err != nil {
			return fmt.Errorf("re-wrapping %s: %w", filepath.Base(f.path), err)
		}
	}
	return nil
}
