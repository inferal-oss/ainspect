# ainspect

Inspect running AI coding agents — Claude Code and Codex — from one CLI.

```
ainspect            # same as `ainspect top`
ainspect top        # live, btop-style view
ainspect ps         # one snapshot: each chat with its process tree
ainspect ps -g      # one line per chat
ainspect ps -a      # include shared hosts (codex app-server) and desktop apps
ainspect ps --json  # for scripts
ainspect goto <id-prefix | pid | title words>   # focus a chat's tab/window
ainspect pause <chat | pid>    # SIGSTOP a chat, or a process and its subtree
ainspect resume <chat | pid>   # SIGCONT it again
```

Pausing stops parents before children (then sweeps once more for anything
spawned meanwhile) and resumes children first. ainspect never stops itself
or the terminal it runs in. Pausing a Claude chat freezes the `claude`
process too; pausing a Codex Desktop thread stops only its tools, since the
app-server is shared.

## How processes are attributed to chats

* **Claude Code** registers each live session in `~/.claude/sessions/<pid>.json`
  (CLI and Claude Desktop alike) — name, cwd, status.
* Both agents export their chat ID to the tools they spawn:
  `CLAUDE_CODE_SESSION_ID` and `CODEX_THREAD_ID`. ainspect reads those from
  each process's environment (`kern.procargs2` on macOS, `/proc/<pid>/environ`
  on Linux), so even daemonised children are counted toward the chat that
  started them.
* Otherwise a process inherits its parent's chat. Processes serving many
  chats (a Codex `app-server`, desktop app helpers) form their own rows.
* Codex thread titles, models and token counts come from
  `~/.codex/state_*.sqlite`, opened read-only.

## Telemetry

| | macOS | Linux |
|-|-|-|
| CPU, threads | `proc_pid_rusage` | `/proc/<pid>/stat` |
| Memory | physical footprint | RSS |
| Disk I/O | `proc_pid_rusage` | `/proc/<pid>/io` |
| Network | `nettop` | not yet |

## Going to a chat

`enter` / double-click in `top`, or `ainspect goto`:

* Terminal sessions: walks up to the terminal emulator and focuses the exact
  tab by tty — Ghostty, Terminal.app, iTerm2 (AppleScript), WezTerm
  (`wezterm cli`), and through tmux. Other emulators are just raised.
* Claude Desktop: `claude://code/continue?session=…`
* Codex Desktop: `codex://threads/<thread-id>`

macOS asks once for permission to automate your terminal.

## Guardian

Keeps runaway agent tool runs (builds, test suites, data jobs…) from freezing
the machine. It watches the kernel's memory pressure and free-memory trend,
plus CPU saturation, and steps in while the machine is still usable:

| level | when | action |
|-|-|-|
| elevated | ≤20% free, kernel "warn", or exhaustion forecast < 5m | notify |
| high | ≤12% free or forecast < 2m | deprioritize the fastest-growing tool run |
| critical | ≤6% free, kernel "critical", or forecast < 30s | pause the fastest-growing tool run |
| CPU | ≥95% busy for 15s, agents using ≥ half the machine | deprioritize the heaviest tool run |

* A *tool run* is the subtree an agent started (e.g. `bash -lc cargo build`
  and everything under it). Agents themselves, desktop apps and ainspect's
  own terminal are never touched.
* Deprioritizing uses macOS's background policy (throttles CPU, disk and
  network; fully reversible). On Linux it renices to 19, which only root can
  undo.
* At most one action every 5s; restored processes are left alone for 10m.
* Every step goes to `~/Library/Logs/ainspect/guardian.jsonl`
  (`$XDG_STATE_HOME/ainspect/` on Linux), which is also how a later run knows
  what to restore.

In `top`: `G` arms it (or start with `top -G`); the UI turns green while armed
and shifts to yellow, orange and red as things get worse. `l` opens the
guardian view: active interventions (`r` restore, `R` restore all) and the
log. Headless: `ainspect guardian` (`--watch` to only assess),
`ainspect guardian log`, `ainspect guardian restore <id|pid>|--all`.

## top keys

`↑↓`/wheel select · `enter`/double-click go · `t` inline process trees ·
`tab` process pane · `z` pause/resume the chat (or, in the process pane, the
process and its subtree) · `←→`, `c m d n p r` or click a header to sort ·
`f` freeze row order while values keep updating · `G` guardian · `l` guardian
view · `/` filter · `h` hosts ·
`+`/`-` interval · `space` pause refreshing · `q` quit
