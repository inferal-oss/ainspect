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
ainspect pin <chat | pid> [--cpus 0-3]   # pin (macOS: to efficiency cores)
ainspect unpin <chat | pid>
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
* macOS hides the environment of Apple platform binaries (`/bin/zsh`,
  `/usr/bin/make`, …), so a process whose environment is unreadable joins the
  chat found among its descendants. A readable environment without the chat
  variable stops that walk, which keeps your own shells out.
* As a last resort, a Codex tool run is matched to the one recently active
  thread whose working directory contains its own; such chats are marked ◌.
* Chat titles: names you gave a chat win (Codex's thread name, a Claude
  rename), then the agent's generated title.
* Chats stay listed, idle, for 3 minutes after their last process exits, so
  Codex threads don't blink out between tool runs.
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

## Following a chat or a process

In `top`, `o` on a chat opens its transcript in the bottom panel and follows
it live: your messages, the agent's replies, tool calls and (folded) results.
Scroll up with ↑/wheel/PgUp to pause following and page back through
history, which loads on demand (Codex transcripts can be hundreds of MB);
End or `F` resumes following.

Consecutive tool calls between messages collapse into one line (`⚙ 12 tool
calls  Bash×8 Read×3 Edit  ✗1`). ↑↓ select, enter/→ expands a group into one
headline per call (with ✓/✗ and output size, `⋯` while running) and a call
into its input and output; ← collapses. `x` cycles all tool calls between
collapsed, headlines and expanded. Clicking a row toggles it.

`o` in the process pane shows where the selected process's stdin, stdout and
stderr go (file, terminal, or a pipe and which process reads it) and follows
its output when it is written to a file, or another log the process has
open for writing. Output going into a pipe can't be read without taking it
from the agent; the chat log shows it once the agent records it.

## Scheduling and pinning

`s` in `top` swaps the I/O columns for scheduling ones:

* **WAIT%**: time spent runnable but waiting for a core (percent of one
  core). Red when a process waits at least a third as long as it runs:
  it is starved by contention.
* **IPC**: instructions retired per cycle (macOS). Low IPC means stalls,
  usually on memory and cache misses; true cache-miss counters need root.
* **P%**: share of CPU time on performance cores (Apple silicon).
* **CSW/s**, **PGIN/s**: context switches and pages read from disk.

Linux reads run-queue wait from `/proc/<pid>/schedstat`; IPC needs
`perf_event_open` and isn't collected yet.

`a` pins the selected chat (or, in the process pane, a process and its
children); `ainspect pin`/`unpin` do the same from the CLI. On Linux that is
real CPU affinity on every thread (`--cpus 0-3`). macOS has no affinity API:
the only steering is moving processes to the efficiency cores (the
background policy), which is what pinning does there. You can't force a
process onto the P-cores, but pinning its noisy neighbours frees them.

## Guardian

Keeps runaway agent tool runs (builds, test suites, data jobs…) from freezing
the machine. It watches the kernel's memory pressure and free-memory trend,
plus CPU saturation, and steps in while the machine is still usable:

| level | when | action |
|-|-|-|
| elevated | ≤20% free, kernel "warn", or exhaustion forecast < 5m | notify |
| high | ≤12% free or forecast < 2m | deprioritize the fastest-growing tool run |
| critical | ≤6% free, kernel "critical", or forecast < 30s | pause the fastest-growing tool run, or, if nothing is growing, the largest (≥ 2 GB) so it can be paged out without thrashing |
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

In `top` it is armed by default (`G` toggles, `--guardian=false` starts
disarmed); the UI is green while armed
and shifts to yellow, orange and red as things get worse. `l` opens the
guardian view: active interventions (`r` restore, `R` restore all) and the
log. Headless: `ainspect guardian` (`--watch` to only assess),
`ainspect guardian log`, `ainspect guardian restore <id|pid>|--all`.

## top keys

`↑↓`/wheel select · `enter`/double-click go · `o` chat log / process output ·
`t` subagents under their
chats (Codex child threads with their own processes and metrics; Claude
subagents, which run inside the parent process, as info rows; running ones
and those active in the last 15 minutes) ·
`tab` process pane · `s` scheduling columns · `a` pin/unpin · `P` toggles
grouping chats by project, on by default (`--projects=false` to start
ungrouped; worktrees count as their repository) · `z` pause/resume the chat (or, in the process pane, the
process and its subtree) · `←→`, `c m d n p r` or click a header to sort ·
`f` freeze row order while values keep updating · `G` guardian · `l` guardian
view · `/` filter · `h` hosts ·
`+`/`-` interval · `space` pause refreshing · `q` quit
