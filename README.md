# Witchmail

Local deploy console for CTF attack-defense tooling. One dark UI, one binary:
deploy **Packmate** (classic or Spider UI), **CulhwchFarm** and **Foxy** to a
vulnbox over SSH (or run the same actions in a local shell), then scan the
services directory, probe published ports and download a services archive.

![witchmail](web/witchmail.svg)

## Platforms

Witchmail itself runs on Linux, macOS and Windows (single Go binary or Docker).
SSH targets are POSIX boxes; local-shell mode uses `bash`/`sh`, and on Windows
it needs Git Bash (`WITCHMAIL_SHELL` can point to any POSIX shell).

## Install

### One-liner (Linux / macOS / WSL / Git Bash)

```bash
curl -fsSL https://raw.githubusercontent.com/yuyux9/witchmail/main/install.sh | bash
```

Downloads the latest release binary into `~/.local/bin`. No release or no Go
on the machine? Use the source build, which **installs the Go toolchain
automatically** when it is missing:

Pipe into `bash`, not `sh`: on Debian/Ubuntu `/bin/sh` is dash, which cannot
parse the bash-based installer. (`sh` is fine only where `/bin/sh` is bash.)

```bash
curl -fsSL https://raw.githubusercontent.com/yuyux9/witchmail/main/install.sh | bash -s -- --source
```

### Go install

```bash
go install github.com/yuyux9/witchmail@latest
```

The web UI is embedded, the result is a single binary.

### Releases

Prebuilt binaries for Linux (amd64/arm64), macOS (amd64/arm64) and Windows
(amd64) are published on the
[releases page](https://github.com/yuyux9/witchmail/releases).

### Run

```bash
witchmail -listen 127.0.0.1:7777
# or from a checkout
go run . -listen 127.0.0.1:7777
```

Open <http://127.0.0.1:7777>, add a target (SSH credentials or local mode),
pick a tool and deploy.

### Docker

```bash
docker build -t witchmail .
docker run --rm -p 127.0.0.1:7777:7777 -v "$PWD/data:/data" witchmail
```

## Features

- Targets: SSH (password or key) and local shell, optional `sudo -n`.
- Packmate: clone/update the selected branch, write `.env`, build or pull a
  prebuilt image, custom web port.
- CulhwchFarm: clone/update, rewrite `SERVER_PASSWORD`, compose up.
- Foxy: clone/update and install runtime dependencies.
- Services: finds compose files on the target, extracts **host** ports
  (string/int/long syntax), probes them via `/dev/tcp` + HTTP status.
- Archive: tars the services directory on the target and downloads it locally.
- Live console with per-job logs; everything runs as a background job.

## Security notes

- Binds `127.0.0.1` by default.
- Targets and passwords are stored in `data/targets.json` with mode `0600`;
  there is no encryption — treat the machine as trusted.
- SSH host keys are not verified (operator tool for throwaway CTF boxes).

## Cross-compilation

```bash
make release   # dist/witchmail-{linux,darwin,windows}-{amd64,arm64}
```

## Layout

```
main.go      API, jobs, targets store
runner.go    local/SSH command runners
deploy.go    Packmate / Farm / Foxy deploy scripts
services.go  compose parsing, port probing, archive
web/         embedded UI (no build step)
```
