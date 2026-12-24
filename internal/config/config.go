package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/stubbedev/phix/internal/sops"
)

const (
	Name             = "phix"
	FileName         = "config.yaml"
	EnvConfig        = "PHIX_CONFIG"
	EnvFlakeDir      = "PHIX_FLAKE_DIR"
	EnvNixOSConfig   = "PHIX_NIXOS_CONFIG"
	EnvHookFlake     = "PHIX_FLAKE"
	EnvXDGConfigHome = "XDG_CONFIG_HOME"
	EnvHome          = "HOME"
)

type Platform int

const (
	NixOS Platform = iota + 1
	Android
)

const profilesDir = "/nix/var/nix/profiles/"

type platformSpec struct {
	name           string
	label          string
	configurations string
	profile        string
	running        string
	rootProfile    bool
	targetHost     bool
}

var platformSpecs = [...]platformSpec{
	NixOS: {
		name:           "nixos",
		label:          "NixOS",
		configurations: "nixosConfigurations",
		profile:        profilesDir + "system",
		running:        "/run/current-system",
		rootProfile:    true,
		targetHost:     true,
	},
	Android: {
		name:           "android",
		label:          "nix-on-droid",
		configurations: "nixOnDroidConfigurations",
		profile:        profilesDir + "nix-on-droid",
	},
}

func Platforms() []Platform {
	out := make([]Platform, 0, len(platformSpecs)-1)
	for p := NixOS; int(p) < len(platformSpecs); p++ {
		out = append(out, p)
	}
	return out
}

func (p Platform) spec() platformSpec { return platformSpecs[p] }

func (p Platform) String() string { return p.spec().name }

func (p Platform) Label() string { return p.spec().label }

func (p Platform) Configurations() string { return p.spec().configurations }

func (p Platform) Profile() string { return p.spec().profile }

func (p Platform) RunningLink() string { return p.spec().running }

func (p Platform) RootProfile() bool { return p.spec().rootProfile }

func (p Platform) TargetHost() bool { return p.spec().targetHost }

func ParsePlatform(s string) (Platform, error) {
	names := make([]string, 0, len(platformSpecs)-1)
	for _, p := range Platforms() {
		if p.String() == s {
			return p, nil
		}
		names = append(names, p.String())
	}
	return 0, fmt.Errorf("platform %q is not one of %s", s, strings.Join(names, ", "))
}

type Choice struct {
	Name        string
	Description string
}

type Command struct {
	Name        string
	Description string
	Exec        string
	Complete    []Choice
}

type EnvVar struct {
	Name  string
	Value string
}

type Hook struct {
	Description string
	Exec        string
	Args        []string
	Env         []EnvVar
	SecretEnv   []EnvVar
}

type RecipientFile struct {
	Name string
	File string
}

type Config struct {
	Flake      string
	Platform   Platform
	Attr       string
	SSHKey     string
	Recipients []RecipientFile
	ExecPath   []string
	PreSwitch  []Hook
	PostSwitch []Hook
	Commands   []Command
}

func (c Config) FlakeRef() string { return "path:" + c.Flake }

func (c Config) Configurations() string { return c.FlakeRef() + "#" + c.Platform.Configurations() }

func (c Config) Installable(attrPath ...string) string {
	return c.Configurations() + "." + strings.Join(append([]string{c.Attr}, attrPath...), ".")
}

func (c Config) SSHPublicKey() string { return c.SSHKey + ".pub" }

var (
	attrPattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_'-]*$`)
	commandPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

type fileChoice struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

type fileCommand struct {
	Name        string       `yaml:"name"`
	Description string       `yaml:"description"`
	Exec        string       `yaml:"exec"`
	Complete    []fileChoice `yaml:"complete"`
}

type fileHook struct {
	Description string            `yaml:"description"`
	Exec        string            `yaml:"exec"`
	Args        []string          `yaml:"args"`
	Env         map[string]string `yaml:"env"`
	SecretEnv   map[string]string `yaml:"secret_env"`
}

type fileRecipient struct {
	Name string `yaml:"name"`
	File string `yaml:"file"`
}

type file struct {
	Flake      string          `yaml:"flake"`
	Platform   string          `yaml:"platform"`
	Attr       string          `yaml:"attr"`
	SSHKey     string          `yaml:"ssh_key"`
	Recipients []fileRecipient `yaml:"recipients"`
	ExecPath   []string        `yaml:"exec_path"`
	Hooks      struct {
		PreSwitch  []fileHook `yaml:"pre_switch"`
		PostSwitch []fileHook `yaml:"post_switch"`
	} `yaml:"hooks"`
	Commands []fileCommand `yaml:"commands"`
}

func ValidateAttr(attr string) error {
	if !attrPattern.MatchString(attr) {
		return fmt.Errorf("attr %q is not a Nix attribute name", attr)
	}
	return nil
}

func DefaultPath(getenv func(string) string) (string, error) {
	if p := getenv(EnvConfig); p != "" {
		return p, nil
	}
	if x := getenv(EnvXDGConfigHome); x != "" {
		return filepath.Join(x, Name, FileName), nil
	}
	home := getenv(EnvHome)
	if home == "" {
		return "", fmt.Errorf("locating the %s config: none of %s, %s or %s is set", Name, EnvConfig, EnvXDGConfigHome, EnvHome)
	}
	return filepath.Join(home, ".config", Name, FileName), nil
}

func CacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locating the %s cache directory: %w", Name, err)
	}
	return filepath.Join(dir, Name), nil
}

func Load(path string, getenv func(string) string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("reading phix config: %w", err)
	}
	cfg, err := Parse(data, getenv)
	if err != nil {
		return Config{}, fmt.Errorf("parsing phix config %s: %w", path, err)
	}
	flake, err := resolveDir(cfg.Flake)
	if err != nil {
		return Config{}, err
	}
	cfg.Flake = flake
	return cfg, nil
}

func Parse(data []byte, getenv func(string) string) (Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var f file
	if err := dec.Decode(&f); err != nil {
		return Config{}, err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("more than one YAML document")
	}

	platform, err := ParsePlatform(f.Platform)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		Flake:    f.Flake,
		Platform: platform,
		Attr:     f.Attr,
		SSHKey:   f.SSHKey,
		ExecPath: f.ExecPath,
	}
	if dir := getenv(EnvFlakeDir); dir != "" {
		cfg.Flake = dir
	}
	if attr := getenv(EnvNixOSConfig); attr != "" && platform == NixOS {
		cfg.Attr = attr
	}

	if cfg.Flake == "" {
		return Config{}, errors.New("flake is empty")
	}
	if err := ValidateAttr(cfg.Attr); err != nil {
		return Config{}, err
	}
	if !filepath.IsAbs(cfg.SSHKey) {
		return Config{}, fmt.Errorf("ssh_key %q is not an absolute path", cfg.SSHKey)
	}
	for _, dir := range cfg.ExecPath {
		if !filepath.IsAbs(dir) {
			return Config{}, fmt.Errorf("exec_path entry %q is not an absolute path", dir)
		}
	}
	if cfg.Recipients, err = parseRecipients(f.Recipients); err != nil {
		return Config{}, err
	}
	if cfg.PreSwitch, err = parseHooks(preSwitchKey, f.Hooks.PreSwitch); err != nil {
		return Config{}, err
	}
	if cfg.PostSwitch, err = parseHooks(postSwitchKey, f.Hooks.PostSwitch); err != nil {
		return Config{}, err
	}
	commands, err := parseCommands(f.Commands)
	if err != nil {
		return Config{}, err
	}
	cfg.Commands = commands
	return cfg, nil
}

func parseRecipients(in []fileRecipient) ([]RecipientFile, error) {
	out := make([]RecipientFile, len(in))
	for i, r := range in {
		if !sops.TrustNamePattern.MatchString(r.Name) {
			return nil, fmt.Errorf("recipient name %q must match %s", r.Name, sops.TrustNamePattern)
		}
		if !filepath.IsAbs(r.File) {
			return nil, fmt.Errorf("recipient %q: file %q is not an absolute path", r.Name, r.File)
		}
		out[i] = RecipientFile(r)
	}
	return out, nil
}

func parseCommands(in []fileCommand) ([]Command, error) {
	seen := make(map[string]bool, len(in))
	out := make([]Command, 0, len(in))
	for _, c := range in {
		if !commandPattern.MatchString(c.Name) {
			return nil, fmt.Errorf("command name %q must match %s", c.Name, commandPattern)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("command %q is declared twice", c.Name)
		}
		seen[c.Name] = true
		if !filepath.IsAbs(c.Exec) {
			return nil, fmt.Errorf("command %q: exec %q is not an absolute path", c.Name, c.Exec)
		}
		choices := make([]Choice, len(c.Complete))
		for i, ch := range c.Complete {
			if ch.Name == "" {
				return nil, fmt.Errorf("command %q: completion %d has an empty name", c.Name, i)
			}
			choices[i] = Choice(ch)
		}
		out = append(out, Command{Name: c.Name, Description: c.Description, Exec: c.Exec, Complete: choices})
	}
	return out, nil
}

const (
	preSwitchKey  = "pre_switch"
	postSwitchKey = "post_switch"
)

func parseHooks(key string, in []fileHook) ([]Hook, error) {
	out := make([]Hook, len(in))
	for i, h := range in {
		if h.Description == "" {
			return nil, fmt.Errorf("%s hook %d has no description", key, i)
		}
		if !filepath.IsAbs(h.Exec) {
			return nil, fmt.Errorf("%s hook %q: exec %q is not an absolute path", key, h.Description, h.Exec)
		}
		env, err := envVars(key, h.Description, "env", h.Env)
		if err != nil {
			return nil, err
		}
		secretEnv, err := envVars(key, h.Description, "secret_env", h.SecretEnv)
		if err != nil {
			return nil, err
		}
		for _, v := range secretEnv {
			if v.Value == "" {
				return nil, fmt.Errorf("%s hook %q: secret_env %s names no secret", key, h.Description, v.Name)
			}
		}
		out[i] = Hook{Description: h.Description, Exec: h.Exec, Args: h.Args, Env: env, SecretEnv: secretEnv}
	}
	return out, nil
}

func envVars(key, hook, field string, in map[string]string) ([]EnvVar, error) {
	out := make([]EnvVar, 0, len(in))
	for _, name := range slices.Sorted(maps.Keys(in)) {
		if !envNamePattern.MatchString(name) {
			return nil, fmt.Errorf("%s hook %q: %s name %q is not an environment variable name", key, hook, field, name)
		}
		out = append(out, EnvVar{Name: name, Value: in[name]})
	}
	return out, nil
}

func resolveDir(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolving flake directory %s: %w", dir, err)
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("resolving flake directory %s: %w", dir, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("resolving flake directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("resolving flake directory %s: %s is not a directory", dir, abs)
	}
	return abs, nil
}
