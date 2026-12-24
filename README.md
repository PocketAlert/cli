<div align="center">

# Pocket Alert CLI

**Push notifications to your phone from the terminal, scripts and CI.**

Find out when a deploy finishes, a backup fails or a server goes down, without watching logs.

[![Release](https://img.shields.io/github/v/release/PocketAlert/cli?color=f97316)](https://github.com/PocketAlert/cli/releases/latest)
[![Build](https://github.com/PocketAlert/cli/actions/workflows/release.yml/badge.svg)](https://github.com/PocketAlert/cli/actions/workflows/release.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

[Website](https://pocketalert.app) · [Documentation](https://info.pocketalert.app/cli) · [Releases](https://github.com/PocketAlert/cli/releases)

<img src="assets/tui.png" alt="pocketalert ui: inbox with levels, applications and a message preview" width="900">

</div>

## Features

- **Send from anywhere.** Run one command from a shell, a cron job, a Dockerfile or a GitHub Actions step.
- **Never miss a long job.** `pocketalert exec -- make release` notifies you with the exit code, the duration and the last lines of output.
- **Watch logs.** Pipe `tail -f` into `pocketalert watch`; bursts arrive as one push.
- **Ask and wait.** `pocketalert ask "Deploy?"` blocks until you tap Approve or Deny, and the exit code tells your script which.
- **Approve coding agents from your phone.** `pocketalert hooks install` turns permission prompts of Claude Code, Codex, Qwen Code, OpenCode and Devin (Windsurf) into a push with Approve / Deny / Reply buttons. Gemini CLI, Copilot CLI, Factory Droid, Cursor and Cline get notifications.
- **Alert levels.** Levels run from `silent` to `critical`, and critical alerts get through Do Not Disturb.
- **Action buttons.** Open a URL, call a webhook or copy text right from the notification.
- **Scheduled delivery.** Send at a set time or after a delay, and cancel any time.
- **Interactive mode.** `pocketalert ui` opens a full-screen inbox where you read, search, compose and manage everything from the keyboard.
- **Script-friendly.** Every command supports `--json`, errors go to stderr, and exit codes are reliable.

## Quick start

```bash
# 1. Install
brew install pocketalert/tap/pocketalert

# 2. Paste your API key from https://pocketalert.app/account/apikeys
pocketalert auth

# 3. Send your first notification
pocketalert send "Hello" "It works 🎉"
```

To receive it, install the Pocket Alert app ([iOS](https://apps.apple.com/us/app/pocket-alert/id6446805143), [Android](https://play.google.com/store/apps/details?id=com.pocketalert.app)) and sign in.

## Install

| Method | Command |
|---|---|
| Homebrew (macOS, Linux) | `brew install pocketalert/tap/pocketalert` |
| Script (macOS, Linux) | `curl -fsSL https://raw.githubusercontent.com/PocketAlert/cli/main/install.sh \| sh` |
| PowerShell (Windows) | `irm https://raw.githubusercontent.com/PocketAlert/cli/main/install.ps1 \| iex` |
| Go | `go install github.com/PocketAlert/cli/cmd/pocketalert@latest` |

Both scripts check the SHA-256 checksum. On macOS and Linux the binary goes to `/usr/local/bin`, or to `~/.local/bin` if that is not writable. On Windows it goes to `%LOCALAPPDATA%\Programs\pocketalert`, which is added to your PATH; no administrator rights are needed. To pin a version, set `POCKETALERT_VERSION=v2.1.0`.

<details>
<summary><b>Manual download</b></summary>

These links always point to the latest release:

| Platform | Archive |
|---|---|
| macOS Apple Silicon | [pocketalert_darwin_arm64.tar.gz](https://github.com/PocketAlert/cli/releases/latest/download/pocketalert_darwin_arm64.tar.gz) |
| macOS Intel | [pocketalert_darwin_amd64.tar.gz](https://github.com/PocketAlert/cli/releases/latest/download/pocketalert_darwin_amd64.tar.gz) |
| Linux x86-64 | [pocketalert_linux_amd64.tar.gz](https://github.com/PocketAlert/cli/releases/latest/download/pocketalert_linux_amd64.tar.gz) |
| Linux ARM64 | [pocketalert_linux_arm64.tar.gz](https://github.com/PocketAlert/cli/releases/latest/download/pocketalert_linux_arm64.tar.gz) |
| Windows x86-64 | [pocketalert_windows_amd64.zip](https://github.com/PocketAlert/cli/releases/latest/download/pocketalert_windows_amd64.zip) |

Checksums: [checksums.txt](https://github.com/PocketAlert/cli/releases/latest/download/checksums.txt).

```bash
tar -xzf pocketalert_*.tar.gz && sudo mv pocketalert /usr/local/bin/
xattr -d com.apple.quarantine /usr/local/bin/pocketalert   # macOS, if Gatekeeper blocks it
```

</details>

## Interactive mode

```bash
pocketalert ui
```

`pocketalert ui` opens a full-screen app:

- a live inbox with a preview pane, search and an unread filter;
- a compose form with every send option;
- scheduled messages, applications, devices and webhooks, including webhook request history.

New messages appear automatically.

| Key | Action |
|---|---|
| `tab`, `1`…`5` | Inbox, Scheduled, Applications, Devices, Webhooks |
| `enter` / `esc` | Open / back. On an application or device: show its messages |
| `n` | New message (`ctrl+s` sends) |
| `f` | Resend or duplicate the selected message |
| `r` / `a` / `u` | Toggle read / mark all read / unread only |
| `d` | Delete, cancel or remove (asks first) |
| `/` | Search |
| `y` | Copy the text, TID or webhook URL |
| `?` | All shortcuts |

## Send notifications

```bash
pocketalert send "Deploy finished" "v1.4.2 is live"
pocketalert send "Disk 95%" "/var is almost full" --level high
df -h | pocketalert send "Disk report"                 # message from stdin
TID=$(pocketalert send "Build" "started" -q)           # print only the TID
```

| Flag | Description |
|---|---|
| `-a, --app <tid>` | Application |
| `-d, --device <tid>` | Device (default: all devices) |
| `-l, --level` | `silent`, `low`, `default`, `high`, `critical` |
| `--action type:label:value` | Button (`view`, `http` or `copy`), up to 3 |
| `--image <file\|url>` | Image attachment |
| `--at <time>` / `--in <delay>` | Schedule: `"2026-10-20 09:00"`, `30m`, `1d12h` |

```bash
# Critical alert with buttons
pocketalert send "Deploy failed" "main@4f2c" -l critical \
  --action "view:Open logs:https://ci.example.com/run/1" \
  --action "http:Retry:https://ci.example.com/run/1/retry" \
  --action "copy:Copy SHA:4f2c9e1"

# Scheduled
pocketalert send "Standup" "In 10 minutes" --at "2026-10-20 09:50"
pocketalert scheduled list
pocketalert scheduled cancel <tid>
```

> The critical level and images need a paid plan. On the free plan critical is delivered as high and the CLI tells you so; a message with an image is refused with an error.

## Get notified when a command finishes

```bash
pocketalert exec -- make release
pocketalert exec --on failure -l critical -- ./backup.sh
pocketalert exec -t "Nightly import" --tail 20 -- python import.py
```

The command's output shows as usual. When it exits, you get a push with ✓ or ✗, the duration and the last lines of output. `exec` passes the exit code through, so it is safe to use in CI and in `set -e` scripts.

## Ask and wait for an answer

```bash
if pocketalert ask "Deploy v1.4.2 to production?"; then ./deploy.sh; fi
pocketalert ask "Restart the database?" --options restart,skip --default skip --timeout 5m
reason=$(pocketalert ask "Why roll back?" --text)
```

The question arrives as a push with answer buttons (Approve / Deny unless you pass `--options`). Your own options need an unlocked phone, except the `--default` one. The answer is printed to stdout, and the exit code tells scripts what happened: `0` for the first option, `1` for another option or a text reply, `2` for no answer within `--timeout` (default 10m). With `--default` an unanswered question resolves to that option instead. Ctrl-C cancels the question and removes the push.

## Connect a coding agent

```bash
pocketalert hooks install                      # Claude Code, all projects
pocketalert hooks install --agent codex
pocketalert hooks install --scope project --app <app-tid> --timeout 5m
pocketalert hooks status
pocketalert hooks uninstall --agent codex
```

| Agent | `--agent` | Approve on the phone | Push when it needs you | Push when it finishes |
|-------|-----------|:---:|:---:|:---:|
| Claude Code | `claude-code` (default) | ✓ | ✓ | ✓ |
| Codex | `codex` | ✓ | ✓ | ✓ |
| Qwen Code | `qwen-code` | ✓ | ✓ | ✓ |
| OpenCode | `opencode` | ✓ | ✓ | ✓ |
| Devin (Windsurf) | `windsurf` | ✓ | ✓ | ✓ |
| Gemini CLI | `gemini-cli` | | ✓ | ✓ |
| Copilot CLI | `copilot` | | ✓ | ✓ |
| Factory Droid | `droid` | | ✓ | ✓ |
| Cursor | `cursor` | | | ✓ |
| Cline | `cline` | | | ✓ |

The last five have no hook that runs only when they are about to ask and accepts an answer, so you still approve on the computer.

In OpenCode the prompt also stays open on the computer: whoever answers first decides, and the push goes away. Windsurf is now Devin Desktop, and the same hooks work in Devin CLI. For Cline the hook covers the editor extension and the CLI.

After installing, restart the agent. Codex also skips new hooks until you open `/hooks` and trust them, and asks again after every change.

A permission prompt becomes a push with **Approve**, **Deny** and **Reply** buttons. A text reply denies the action and passes your text to the agent as the reason. Approve and Reply need an unlocked phone; Deny works from the lock screen. The push shows the whole call: the command or file first, then every other field (file content, edits, flags), and `Run WITHOUT SANDBOX` when Claude Code asks to skip the sandbox. Line breaks show as ⏎ and invisible characters as their code, like `[U+202E]`: a command that contains one is hiding something, so deny it. For `.env`, credentials and other secret files the push says `content withheld` and shows only the size and the variable names, never the values; for private keys and certificates, only the size. Scripts and code are never withheld, whatever their name. Commands over 1000 characters and details over 2000 are shortened in the middle, with a note of how many characters are hidden. If a call can't be shown in full in a way you can trust, for example a command next to a path to `.env`, there is no Approve button: you get a plain push and answer on the computer. `--no-notify` and `--no-stop` turn the other pushes off; `--no-approve` leaves the decision in the terminal and only notifies you.

No answer within `--timeout` (default 10m) counts as Deny; with `--on-timeout ask` the prompt stays in the terminal instead. If the API can't be reached, the hook steps aside and the agent asks in the terminal as usual. Install only adds its own entries and leaves the rest of the settings file as it was; uninstall removes only them.

## Watch a log

```bash
tail -f app.log | grep --line-buffered ERROR | pocketalert watch -t "app errors"
journalctl -fu nginx | pocketalert watch --batch 1m -l high
```

Lines that arrive within `--batch` (default 5s) are grouped into one notification. A burst of errors costs one message from your daily quota.

## Recipes

**GitHub Actions**

```yaml
- name: Deploy
  run: pocketalert exec -t "Deploy ${{ github.ref_name }}" -- make deploy
  env:
    POCKETALERT_API_KEY: ${{ secrets.POCKETALERT_API_KEY }}
```

**GitHub Actions: approve a deploy from your phone**

```yaml
- name: Wait for approval
  run: pocketalert ask "Deploy ${{ github.sha }} to production?" --timeout 30m
  timeout-minutes: 31
  env:
    POCKETALERT_API_KEY: ${{ secrets.POCKETALERT_API_KEY }}
- name: Deploy
  run: make deploy
```

**Cron: alert only when the backup fails**

```cron
0 3 * * * /usr/local/bin/pocketalert exec --on failure -l critical -- /opt/backup.sh
```

**Health check**

```bash
systemctl is-active --quiet nginx || pocketalert send "nginx down" "on $(hostname)" -l critical
```

## Manage your account

```bash
pocketalert messages list | get | read | delete | stats
pocketalert apps     list | get | create | update | delete
pocketalert devices  list | get | rename | delete
pocketalert webhooks list | get | create | update | history | delete
pocketalert forms    list | delete
pocketalert apikeys  list | delete
pocketalert usage                     # today's quota
pocketalert profile
```

Every command accepts `--json`, so you can pipe it into `jq`:

```bash
pocketalert messages list --json | jq -r '.data[].title'
```

For all flags, run `pocketalert <command> --help` or see the [full documentation](https://info.pocketalert.app/cli).

## Configuration

`pocketalert auth` saves the key to `~/.pocketalert/config.json` (mode `0600`). Environment variables take precedence, which is handy in CI and containers:

| Variable | Purpose |
|---|---|
| `POCKETALERT_API_KEY` | API key |
| `POCKETALERT_API_URL` | API base URL (default `https://api.pocketalert.app`) |
| `POCKETALERT_CONFIG` | Config file path |

**Shell completion.** Homebrew sets it up automatically. Otherwise:

```bash
pocketalert completion zsh  > "${fpath[1]}/_pocketalert"
pocketalert completion bash > /etc/bash_completion.d/pocketalert
pocketalert completion fish > ~/.config/fish/completions/pocketalert.fish
```

<details>
<summary><b>Development</b></summary>

```bash
make test        # go test -race ./...
make build       # ./pocketalert
make snapshot    # local GoReleaser build into dist/
```

A single workflow, `.github/workflows/release.yml`, runs the tests on Linux, macOS and Windows and then builds with GoReleaser:

- **Push to main:** releases `v<VERSION>` if that tag doesn't exist yet. Bump the version first:
  ```bash
  scripts/bump-version.sh minor      # or patch, major, 2.1.0
  git commit -am "chore: release v2.1.0" && git push
  ```
  If the version is unchanged, the push only runs the checks.
- **Push a tag `v2.1.0`:** releases that tag. It must match `VERSION`.
- **Pull request or manual run:** runs the tests and builds a snapshot artifact without publishing.

</details>

## License

[MIT](LICENSE)
