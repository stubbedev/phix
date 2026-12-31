package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/stubbedev/phix/internal/agekey"
	"github.com/stubbedev/phix/internal/config"
	"github.com/stubbedev/phix/internal/sops"
	"github.com/stubbedev/phix/internal/ui"
	"github.com/stubbedev/phix/internal/usage"
)

func (a *App) store(cfg config.Config) sops.Store {
	return sops.Store{Flake: cfg.Flake, Console: a.console, Runner: a.runner}
}

func shortHostname() (string, error) {
	host, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("reading the hostname: %w", err)
	}
	short, _, _ := strings.Cut(host, ".")
	return short, nil
}

func (a *App) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:               "whoami",
		Short:             `Print "<name> <age-recipient>" for each of this machine's identities`,
		GroupID:           groupMaintain,
		Args:              noArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			own, err := ownRecipients(cfg)
			if err != nil {
				return err
			}
			for _, r := range own {
				fmt.Fprintln(a.console.Stdout, r)
			}
			return nil
		},
	}
}

func ownRecipients(cfg config.Config) ([]sops.NamedRecipient, error) {
	if len(cfg.Recipients) == 0 {
		host, err := shortHostname()
		if err != nil {
			return nil, err
		}
		derived, err := sops.AgePubkey(cfg.SSHPublicKey())
		if err != nil {
			return nil, err
		}
		return []sops.NamedRecipient{{Name: host, Recipient: derived}}, nil
	}
	return configuredRecipients(cfg.Recipients)
}

func configuredRecipients(files []config.RecipientFile) ([]sops.NamedRecipient, error) {
	own := make([]sops.NamedRecipient, len(files))
	for i, r := range files {
		recipient, err := sops.ReadRecipient(r.File)
		if err != nil {
			return nil, err
		}
		own[i] = sops.NamedRecipient{Name: r.Name, Recipient: recipient}
	}
	return own, nil
}

func (a *App) trustCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "trust [[name] <recipient>]",
		Short: "Add a sops age recipient to " + sops.ConfigFile + " and re-wrap " + sops.SecretsDir + "/*",
		Long: "Add a sops age recipient to " + sops.ConfigFile + " and re-wrap every file under " + sops.SecretsDir + `/.

A recipient is an age key (age1…), a post-quantum age key (age1pq1…, from
age-keygen -pq) or an SSH public key (ssh-ed25519 AAAA…, quoted or not).

  phix trust                    enroll this machine: trust every recipient phix whoami prints
  phix trust <name> <recipient>
  phix trust <recipient>        name it as phix whoami does if the key is ours, else the key's last 8 characters
  cmd | phix trust              read "<name> <recipient>" lines from stdin, e.g. ssh other phix whoami | phix trust

Re-wrapping decrypts every secret, so it only works on a machine that already
can. Enroll one that cannot from itself, through one that can:

  ` + sops.EnrollThroughOther + `

The change is then in the other machine's checkout; commit and push it there.`,
		GroupID:           groupMaintain,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			recipients, err := a.recipientsToTrust(cfg, args)
			if err != nil {
				return err
			}
			for i, r := range recipients {
				if r.Name != "" {
					continue
				}
				if recipients[i].Name, err = autoName(cfg, r.Recipient); err != nil {
					return err
				}
			}
			return a.store(cfg).Trust(cmd.Context(), recipients)
		},
	}
}

func (a *App) recipientsToTrust(cfg config.Config, args []string) ([]sops.NamedRecipient, error) {
	if len(args) == 0 && a.terminal.StdinTTY {
		return ownRecipients(cfg)
	}
	return sops.ParseTrustArgs(args, a.console.Stdin)
}

func autoName(cfg config.Config, recipient agekey.Recipient) (string, error) {
	host, err := shortHostname()
	if err != nil {
		return "", err
	}
	fromSSH, err := sops.LocalRecipients(cfg.SSHPublicKey())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	own, err := configuredRecipients(cfg.Recipients)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, r := range fromSSH {
		own = append(own, sops.NamedRecipient{Name: host, Recipient: r})
	}
	return sops.AutoName(recipient, own), nil
}

func (a *App) secretCmd() *cobra.Command {
	parent := &cobra.Command{
		Use:     "secret <edit|set|rotate> <name>",
		Short:   "Edit, set or rotate an encrypted file under secrets/",
		GroupID: groupMaintain,
		Args:    cobra.ArbitraryArgs,
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return usage.Errorf("secret needs an action: edit, set or rotate")
			}
			return usage.Errorf("secret: unknown action %q (want edit, set or rotate)", args[0])
		},
	}
	parent.AddCommand(
		a.secretAction("edit", "Open secrets/<name> in $EDITOR through sops, binary mode (creates it if absent)", func(cmd *cobra.Command, s sops.Store, path string) error {
			return s.Edit(cmd.Context(), path)
		}),
		a.secretAction("set", "Replace secrets/<name> with a new value (prompts on a TTY, reads stdin otherwise)", func(cmd *cobra.Command, s sops.Store, path string) error {
			value, err := a.readSecretValue(filepath.Base(path))
			if err != nil {
				return err
			}
			if err := s.Set(cmd.Context(), path, value); err != nil {
				return err
			}
			a.console.Out().Done("Updated secrets/%s. Run %s to deploy, then commit.", filepath.Base(path), a.console.OutStyle.Paint("phix switch", ui.Cyan))
			return nil
		}),
		a.secretAction("rotate", "Re-roll the data key of secrets/<name>, recipients unchanged", func(cmd *cobra.Command, s sops.Store, path string) error {
			if err := s.Rotate(cmd.Context(), path); err != nil {
				return err
			}
			a.console.Out().Done("Re-rolled data key for %s. Recipients unchanged.", filepath.Base(path))
			return nil
		}),
	)
	return parent
}

func (a *App) secretAction(name, short string, run func(*cobra.Command, sops.Store, string) error) *cobra.Command {
	return &cobra.Command{
		Use:               name + " <name>",
		Short:             short,
		Args:              exactArgs(1),
		ValidArgsFunction: a.completeSecretNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			store := a.store(cfg)
			path, err := store.ResolveSecret(args[0])
			if err != nil {
				return err
			}
			return run(cmd, store, path)
		},
	}
}

func (a *App) readSecretValue(name string) ([]byte, error) {
	if !a.terminal.StdinTTY {
		data, err := io.ReadAll(a.console.Stdin)
		if err != nil {
			return nil, fmt.Errorf("reading the value of %s from stdin: %w", name, err)
		}
		return sops.ParsePipedValue(data)
	}
	tty, ok := a.console.Stdin.(*os.File)
	if !ok {
		return nil, errors.New("reading a secret: stdin is a terminal but not a file")
	}
	value, err := a.prompt(tty, "New value for "+name+": ")
	if err != nil {
		return nil, err
	}
	confirm, err := a.prompt(tty, "Confirm: ")
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(value, confirm) {
		return nil, errors.New("secret set: values do not match")
	}
	if len(value) == 0 {
		return nil, errors.New("secret set: refusing to write an empty value")
	}
	return value, nil
}

func (a *App) prompt(tty *os.File, label string) ([]byte, error) {
	fmt.Fprint(a.console.Stderr, label)
	value, err := term.ReadPassword(int(tty.Fd()))
	fmt.Fprintln(a.console.Stderr)
	if err != nil {
		return nil, fmt.Errorf("reading a secret from the terminal: %w", err)
	}
	return value, nil
}
