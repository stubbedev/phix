# phix

Build, activate and maintain a NixOS or nix-on-droid flake configuration from
its checkout. Evaluation and builds run as you with `nix build` under a live
build tree; only activation runs as root.

```sh
phix switch        # build, show the closure diff, activate
phix switch --ask  # ... and confirm after the diff, before activating
phix upgrade       # update flake inputs, commit and push flake.lock, switch
phix diff [a] [b]  # package diff between generations (default: previous vs current)
phix diff --inputs [rev]  # flake input changes since a git revision (default: HEAD)
phix generations   # running and boot generations, versions, closure sizes
phix secret        # edit, set or rotate a sops secret under secrets/
phix whoami        # this machine's age recipients, one "<name> <recipient>" line each
phix trust         # enroll this machine, or add a given recipient, and re-wrap secrets/*
phix mcp           # MCP server for nixpkgs, options, flakes, caches and docs
phix service       # run home-manager's systemd user units on Android
phix help          # every verb
```

Builds and substitutions are shown live, in the style of nix-output-monitor:
running builds as a dependency tree with their phase and elapsed time; each
path being substituted with a progress bar, bytes, speed and the substituter
it comes from (then its unpacking progress); an overall download bar with
throughput and an ETA; and a `Builds │ Downloads` table of running, done and
waiting counts. Until builds start, the status line says whether nix is
evaluating or querying caches. The run ends with `Finished at <time> after
<elapsed>`, what was built and fetched, and how much came from each
substituter. Build times are remembered in `~/.cache/phix/build-times.json`
and shown as estimates next to running builds.

`update` and `upgrade` list the flake inputs that changed, with their old
and new revision, last-modified dates and, for GitHub and GitLab inputs, a
compare URL; `phix diff --inputs [rev]` lists the same for the working
tree's `flake.lock` against the one at a git revision.

`--target-host <ssh destination>` (NixOS) evaluates and builds here, diffs
against the remote's running system, then copies the closure with `nix copy
--to ssh://<destination>` and sets the system profile and runs
`switch-to-configuration` there through `ssh` and `sudo`. The verbs keep
their meaning; `build`, `dry-build` and the VM verbs only build locally.
Copying unsigned paths needs your user to be trusted by the remote nix
daemon, as with `nixos-rebuild --target-host`.

`--diff never|always` skips the closure diff or makes a failing one fatal (by
default it only warns). Activation and hook output is condensed to warnings,
errors, unit changes and the bootloader status; the rest is printed only if
the step fails, or always with `-v`.

Commands that change the system, the flake or its secrets (every rebuild
verb, `rollback`, `gc`, `update`, `upgrade`, `trust`, `secret`) take a lock
in `~/.cache/phix/run.lock`; a second one fails at once, naming the pid that
holds it.

## MCP server

`phix mcp` serves a [Model Context Protocol](https://modelcontextprotocol.io)
server for the Nix ecosystem over stdio; it needs no phix config. It queries
live APIs (search.nixos.org, NixHub, FlakeHub, cache.nixos.org, the NixOS
wiki, nix.dev, Noogle, the nix-darwin option docs), so it is more current
than `nix search`.

```json
{ "mcpServers": { "nix": { "command": "phix", "args": ["mcp"] } } }
```

`--transport` picks how clients connect: `stdio` (the default), `http` (MCP
Streamable HTTP, on `127.0.0.1:8765/mcp`) or `sse` (the legacy HTTP+SSE
transport, on `127.0.0.1:8765/sse`), with `--addr` and `--path` to move them.
Over `http` and `sse` many clients share one server, a `/healthz` endpoint
answers, and a client pins the flake directory that `flake-inputs` works on
per request with an `X-Repo-Root` header; over stdio it is taken from the
client's MCP roots. With `PHIX_MCP_TOKEN` set, `http` and `sse` clients must
send it as `Authorization: Bearer <token>` or `X-Mcp-Token`.

Two tools are exposed:

- **`nix`** dispatches on `action`:
  - `search`: keyword search. `source` is `nixos` (default), `home-manager`,
    `darwin`, `flakes`, `flakehub`, `nixvim`, `wiki`, `nix-dev`, `noogle` or
    `nixhub`; for `nixos`, `type` is `packages`, `options`, `programs` or
    `flakes`.
  - `info`: details for an exact package, option, FlakeHub `org/project`,
    wiki or nix.dev page, Noogle function or NixHub package.
  - `stats`: counts per source.
  - `browse`: walk the nix-darwin or Noogle option tree by prefix.
  - `channels`: NixOS channels with their indexed and branch revisions.
  - `flake-inputs`: `type=list|ls|read` over a flake's inputs (runs
    `nix flake archive`).
  - `cache`: binary cache status of a package across systems.
  - `store`: `type=ls|read` of an absolute `/nix/store/` path.
- **`nix_versions`**: version history from NixHub: which nixpkgs commit
  shipped a version, its attribute path and platforms.

Nixvim's option docs moved to a WASM-decoded index, so `source=nixvim`
reports that it is unavailable rather than returning empty results.

## Runtime

phix builds for Linux and macOS (`x86_64-linux`, `aarch64-linux`,
`aarch64-darwin`). CI builds and tests the Linux ones and cross-compiles for
macOS: `nix run
github:stubbedev/phix -- mcp` or `go install github.com/stubbedev/phix@latest`.
The rebuild verbs target NixOS and nix-on-droid; `phix mcp` needs no phix
config and runs on all of them. `phix service` runs on nix-on-droid, where no
systemd does; unit files are parsed with
[go-systemd](https://github.com/coreos/go-systemd).

phix drives `nix`, `git`, `sops`, `sudo` and `systemd-run`; the package puts
`sops` on its PATH. `trust` takes an age key (`age1…`), a post-quantum age key
(`age1pq1…`) or an `ssh-ed25519` public key, validates it in-process, and stores
it in canonical form. `whoami` prints the recipients configured in
`programs.phix.recipients`, for machines that hold native age identities, and
otherwise derives one from the SSH key in-process, so `age` and `ssh-to-age` are
only needed by the test suite, which checks the conversion against `ssh-to-age`.
`trust` reads as many `<name> <recipient>` lines as it is piped and re-wraps
once, so `ssh other phix whoami | phix trust` trusts all of a machine's
identities. Without arguments, at a terminal, it trusts those of the machine it
runs on. Re-wrapping decrypts every secret, so a machine that cannot decrypt yet
is enrolled through one that can: `phix whoami | ssh other phix trust`, then
commit and push on that one.

## Home Manager

The flake exports `homeManagerModules.default`:

```nix
{
  imports = [ inputs.phix.homeManagerModules.default ];

  programs.phix = {
    enable = true;
    flake = "/etc/nixos/dotfiles";
    platform = "nixos"; # or "android" for nix-on-droid
    attr = "desktop";
    recipients = [
      {
        name = "desktop";
        file = "/home/me/.local/share/sops-nix/key.txt.pub";
      }
    ];
    commands = [
      {
        name = "clean";
        description = "Reclaim disk space";
        exec = lib.getExe myCleanScript;
      }
    ];
    preSwitch = [
      {
        description = "Refuse closures over 20 GiB";
        exec = lib.getExe closureSizeCheck;
      }
    ];
    postSwitch = [
      {
        description = "Push the system closure to the binary cache";
        exec = lib.getExe pushScript;
        secretEnv.PUSH_TOKEN = "cache-token";
      }
    ];
  };
}
```

It renders `~/.config/phix/config.yaml`, which phix decodes strictly.
`commands` become `phix <name> [args]`, listed in help and completion.
`preSwitch` hooks run during `switch` and `upgrade` after the build, the
closure diff and the `--ask` confirmation and before activation, with the
new system's store path as their last argument; one that exits non-zero
aborts the switch with an error naming it, before anything is activated.
`postSwitch` hooks run after a successful `switch` or `upgrade` with the
activated generation as their last argument. They are read and run by the
`phix` the switch put on `PATH`, so a switch that upgrades phix runs the new
generation's hooks with the new phix. Both get `PHIX_FLAKE` set;
`secretEnv` variables are decrypted from sops secrets under the flake's
`secrets/`, and a hook whose secret does not exist yet is skipped with a
warning.

`PHIX_CONFIG`, `PHIX_FLAKE_DIR` and `PHIX_NIXOS_CONFIG` override the config file,
the flake directory and the attribute; `--attr` overrides both.

## Android services

nix-on-droid has no init system, so the systemd user units home-manager
generates are written to `~/.config/systemd/user` and never run. On
`platform = "android"` phix runs them itself: `services.*` and
`systemd.user.services` modules work on the phone unchanged, as they do on
NixOS.

```sh
phix service                  # status of every unit
phix service status <unit>    # one unit in detail, with its recent log
phix service start|stop|restart|reload <unit>...
phix service logs [-f] [-n N] [unit]
phix service sync             # apply changed units, as sd-switch does
phix service up | down        # start or stop the supervisor
```

A supervisor process loads the units (fragments, drop-ins, templates,
`.wants`/`.requires` links and systemd's built-in user targets) and starts
everything `default.target` wants. It runs `simple`, `exec`, `oneshot`,
`notify` and `notify-reload` services with their `Exec*=` commands,
`Environment=`/`EnvironmentFile=`, `environment.d` and `user.conf`
environments, `Restart=` policies and start limits, `Wants`/`Requires`/
`Requisite`/`BindsTo`/`PartOf`/`Conflicts` with `After`/`Before` ordering,
`Condition*=`/`Assert*=`, `OnFailure`/`OnSuccess`, stop timeouts escalating
to `SIGKILL` across the process group, `Nice=`, `IOScheduling*=` and `UMask=`.
Timers support `OnCalendar=` (systemd's calendar syntax, including the
shorthands and `~` for days from the end of the month), `OnActiveSec`,
`OnBootSec`, `OnStartupSec`, `OnUnitActiveSec`, `OnUnitInactiveSec`,
`Persistent=` and `RandomizedDelaySec=`. Android has no boot hook for
nix-on-droid, so `OnBootSec` and `OnStartupSec` count from when the
supervisor started. Socket units (`ListenStream`, `ListenDatagram`,
`ListenSequentialPacket` on unix paths or TCP/UDP ports, `Accept=no`) are
activated the systemd way: the supervisor listens and starts the service on
the first connection, passing the sockets as `LISTEN_FDS`. Bare executable
names in `Exec*=` are looked up in the unit's `PATH` and then in systemd's own
`bin`, as systemd's fixed search path would, so units home-manager copies
from systemd (`systemd-tmpfiles-setup.service`) run too.

Directives that only restrict or account for a service (sandboxing,
resource control, `Documentation=`, `WatchdogSec=` and the like) have no
effect in proot; they are accepted and listed under `Ignored` in the status.
Anything else phix cannot honour, such as `Type=forking`, `User=`,
`Accept=yes`, path and mount units, keeps that unit from loading, with the
reason in the status. The other units still run.

The Home Manager module wires it up: every login shell runs `phix service up`,
from `hm-session-vars.sh`, so services start when the nix-on-droid app first
opens a session (and over ssh). Every activation runs `phix service sync`,
which restarts units whose files changed (honouring `X-SwitchMethod=`), stops
removed units and starts new ones. `phix switch` shows these changes the same
way it shows them on NixOS. When phix itself changed, the supervisor restarts
on the new phix. Keep Android from suspending the services with a oneshot
unit that runs `termux-wake-lock`.

It also fills the other gaps nix-on-droid leaves next to a systemd host:
`XDG_RUNTIME_DIR` defaults to `/tmp/runtime-<user>` (nix-on-droid sets none),
and `systemctl --user` and `journalctl --user` are provided for scripts and
habits (`start`, `stop`, `restart`, `reload`, `try-restart` with its aliases
`condrestart` and `try-reload-or-restart`, `reload-or-restart`, `status`,
`list-units`, `list-timers`, `list-sockets`, `is-active`, `is-failed`,
`is-enabled`, `is-system-running`, `daemon-reload`, `reset-failed`, `cat`;
`journalctl -u <unit> [-f] [-n N] [-o cat]`, where `-f` without `-n` starts
with the last 10 lines). Shell completion offers the verbs and unit names.
`enable`, `disable`, `mask`, `unmask`, `link`, `reenable` and `preset` are
refused: units are enabled declaratively through home-manager's
`Install.WantedBy`.

Logs go to `$XDG_STATE_HOME/phix/services/logs/<unit>.log`, one timestamped
line per output line (UTC). Each log rotates once at 1 MiB. Persistent timer
stamps go to `$XDG_STATE_HOME/phix/services/timers/`. The supervisor's
socket lives in `$XDG_RUNTIME_DIR/phix` (or `$TMPDIR/phix-runtime-<uid>/phix`).

## Development

| Recipe | What it does |
| --- | --- |
| `just check` | Every release gate in order: vet, lint, test, build |
| `just vet` | Static analysis with `go vet` |
| `just lint` | `golangci-lint run` against `.golangci.yml` |
| `just test` | `go test ./...` |
| `just build` | Compile-check every package |
| `just fmt` | Format every Go source in place |

The Go toolchain comes from [stubbedev/flakes.nix](https://github.com/stubbedev/flakes.nix):
`direnv allow`, or `nix develop`. `nix build` builds the package
(`nix/package.nix`) and runs the tests; the dev shell is `nix/shell.nix`, the
Home Manager module `nix/hm-module.nix`.
