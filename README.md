# cvox-core

The runtime binary of **cvox**, the Claude Code voice-notification plugin.

> **This is not a CLI for you to install.** The cvox plugin downloads this
> binary and calls it from its hooks. To get voice notifications, install the
> plugin from [cc-plugins](https://github.com/lmk123/cc-plugins) (`plugins/cvox/`).

cvox-core does one thing: read a Claude Code hook event, decide whether it
deserves a voice alert, and speak it.

- `PermissionRequest` → "Claude Code needs permission, from {project}"
- `Stop` → "Claude Code task completed, from {project}"
- every other event is ignored

Speech uses the OS engine: `say` on macOS, `espeak` on Linux (`espeak-ng`
when only that is installed), SAPI through PowerShell on Windows. There are no
desktop notifications.

## Interface with the plugin

This section is the contract between this repository and `plugins/cvox/` in
cc-plugins. A change on either side must be made on both.

### Binary and commands

The binary is `cvox-core` (`cvox-core.exe` on Windows).

| Command | Behavior |
| --- | --- |
| `cvox-core notify` | Reads one hook JSON payload from stdin. **Always exits 0**: every error fails open (no sound, and a debug log line when debug is on), so the hook never reports an error. If stdin is a terminal it does nothing. |
| `cvox-core --version` | Prints `cvox-core <version>`. |

### Options

Options come from the environment variables Claude Code sets for plugin
`userConfig` values: `CLAUDE_PLUGIN_OPTION_<KEY>`, with the key upper-cased.

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `language` | string | `"auto"` | `auto` detects the system language. Otherwise normalized to `en`, `zh-cn`, `ja` or `ko` (`zh_CN.UTF-8`, `zh-TW`, `ja-JP` … all work); unsupported values fall back to `en`. |
| `permission_enabled` | boolean | `true` | Speak on `PermissionRequest`. |
| `permission_message` | string | `""` | Custom permission text. Empty means the built-in text for `language`. |
| `stop_enabled` | boolean | `true` | Speak on `Stop`. |
| `stop_message` | string | `""` | Custom task-completed text. |
| `debug` | boolean | `false` | Log every received event (see below). |

- A missing or empty variable uses the default.
- Booleans are parsed leniently: `true`/`false`/`1`/`0`, case-insensitive,
  surrounding blanks ignored. Anything else uses the default.
- Messages are trimmed of surrounding blanks; a blank message counts as empty.
- Messages support the `{project}` placeholder.

Other environment variables read:

| Variable | Use |
| --- | --- |
| `CLAUDE_PLUGIN_DATA` | Cache, log and session-marker directory. Optional. |
| `CLAUDE_PROJECT_DIR` | Project root, searched for `.cvox.yml` first. Optional. |
| `CLAUDE_CODE_HOST_SESSION_ID` | The session id (`local_…`) Claude Desktop sets for each local session it runs; not set by the plugin. Optional. |

### `{project}`

Resolved in this order, the first non-empty one wins:

1. `project` in `.cvox.yml`, looked up in `CLAUDE_PROJECT_DIR`, then in the
   hook payload's `cwd`.
2. The directory name of the main git repository. In a linked worktree (such
   as a Claude Desktop worktree named `frosty-burnell-ed71e8`) this is the
   repository the worktree belongs to, not the worktree directory. It is
   inferred by reading files only (`.git` file → `gitdir` → `commondir`); no
   `git` process is started.
3. The directory name of `CLAUDE_PROJECT_DIR`, or of `cwd` when that is unset.

The payload's `cwd` falls back to the process working directory.

### `.cvox.yml`

An optional file at the project root, meant to be committed. It has one field:

```yaml
# cvox: the project name spoken in Claude Code voice notifications.
project: My App
```

Other fields are ignored. A missing file, invalid YAML or an empty `project`
silently falls through to the next source.

### Language detection

With `language: auto`, the system language is detected (macOS
`AppleLanguages`, Windows `Get-UICulture`, then `LC_ALL` / `LC_MESSAGES` /
`LANG`). The result is cached in `$CLAUDE_PLUGIN_DATA/detected-language` for
24 hours so the probe command doesn't run on every event. When the probe
command fails or times out, the environment fallback is used for that alert
but not cached; the same goes for Linux and other systems with no probe
command, where the environment is read on every alert. Without
`CLAUDE_PLUGIN_DATA` it is detected on every alert.
Detection is skipped when a custom message is set.

### Debug log

With `debug` on, one line per received event is appended to
`$CLAUDE_PLUGIN_DATA/debug.log` (stderr when `CLAUDE_PLUGIN_DATA` is unset or
not writable). Nothing is ever written into the project directory.

```text
2026-12-06T11:30:00+08:00 event=PermissionRequest tool=Bash cwd=/work/app
2026-12-06T11:31:12+08:00 event=Stop tool= cwd=/work/app muted=child_session
2026-12-06T11:31:40+08:00 error="speak: exec: \"espeak\": executable file not found in $PATH"
```

Events silenced by a built-in mute rule end with `muted=<reason>`: `tool`,
`background_tasks`, `child_session`, `session_pending` or `child_pending`.
Errors that were swallowed (panics included) are logged as `error="…"`. The
log rotates to `debug.log.1` past 1 MiB.

### Built-in mute rules

These are not configurable.

- **PermissionRequest**: Claude Desktop's Preview/Browser tools
  (`mcp__Claude_Preview__*`, `mcp__Claude_Browser__*`) are auto-approved
  without a dialog, so they stay silent. `preview_start` does show a dialog and
  still alerts. A Browser tool asking to allow a new site stays silent too: the
  payload can't tell that case apart.
- **Stop** only alerts when the session is really waiting for the user. It
  stays silent when a background subagent is still running, when a Claude
  Desktop child session finishes a turn it didn't get from the user, when an
  automated turn just started a local session that asked to wake this one
  when it's done, and when an automated turn was woken by reports from
  sessions it started that will all run again on their own (for example,
  each stopped only to wait for a background command). For that last
  rule, every Stop in a Claude Desktop session records whether the session
  will run again on its own as an empty marker file in
  `$CLAUDE_PLUGIN_DATA/pending-sessions/`, named after
  `CLAUDE_CODE_HOST_SESSION_ID`. Every rule fails open: anything unexpected
  means "alert". The transcript is read (in one streaming pass) and the marker
  written only when the Stop alert or debug is on.

### Releases

Pushing a `vX.Y.Z` tag publishes a GitHub Release with bare binaries (no
archives) and a sha256 `checksums.txt`:

```text
cvox-core_<version>_<os>_<arch>[.exe]
```

- `<version>` is the tag without `v`
- `<os>`: `darwin`, `linux`, `windows`; `<arch>`: `amd64`, `arm64`
- `.exe` on Windows only

Download URL:

```text
https://github.com/lmk123/cvox-core/releases/download/v<version>/<asset>
```

The binaries are statically linked (`CGO_ENABLED=0`) and not notarized.

## Development

```bash
go test ./...
go build -o cvox-core .
echo '{"hook_event_name":"Stop","cwd":"'"$PWD"'"}' | ./cvox-core notify
goreleaser check
goreleaser release --snapshot --clean --skip=publish   # binaries in dist/
```

## License

MIT
