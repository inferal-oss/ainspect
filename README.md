<div align="center">

# ainspect

**`top` for AI coding agents.**

See which Claude Code, Codex, pi, opencode, Gemini… chats are eating your CPU and memory,<br>
jump straight to them, and stop a runaway build before it freezes your machine.

[![CI](https://github.com/inferal-oss/ainspect/actions/workflows/ci.yml/badge.svg)](https://github.com/inferal-oss/ainspect/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/inferal-oss/ainspect)](go.mod)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Linux-lightgrey)

<img src="docs/screenshot.svg" alt="ainspect's live view: chats grouped by project with CPU and memory history, and the selected chat's process tree" width="100%">

</div>

## Why

Coding agents run builds, test suites and dev servers on your machine, often
several chats at once. `top` shows you a wall of `node`, `zsh` and `rustc`.
**ainspect shows you which conversation started each of them**, how much they
use, and lets you act on it.

## Features

- **Per-chat resource use.** CPU, memory, disk and network for every session,
  including everything it spawned, with live history graphs.
- **Guardian.** Spots memory or CPU heading toward a freeze, names the
  offender, and deprioritizes or pauses the responsible tool run while the
  machine is still usable. Every step is logged and reversible.
- **Go to the chat.** Focus the exact terminal tab (Ghostty, Terminal.app,
  iTerm2, WezTerm, tmux; on Linux the terminal's Hyprland window) or open
  the conversation in its desktop app.
- **Chat state.** Every chat is marked working, waiting — it needs you —
  or paused. A banner, and a desktop notification when the desktop has a
  way to be told, marks a chat that just went quiet.
- **Follow a chat live.** Read the transcript as it happens, with tool calls
  folded into expandable groups, or tail a process's output.
- **Subagents and projects.** See the subagents each chat spawned and group
  chats by repository, worktrees included.
- **Pause, resume and pin** a chat or any process tree. Run-queue wait,
  instructions per cycle and performance-core share show contention.
- **Clean up after ended chats.** When an agent exits but the dev servers,
  watchers and builds it started keep running, the chat is marked *ended*
  with what it left behind, including listening ports. End the leftovers,
  or reopen the chat where it left off.
- **Usage limits by chat.** See which chats are eating your weekly limit,
  in percent per hour, and when it runs out at this pace, closed chats
  included. [`ainspect burn`](#where-your-limits-go) explains why: when the pace changed, how much
  goes to waiting, large contexts and repeats, which chats spawned hundreds
  of agents, which goals have no budget.
- **Any harness.** Eight are built in; anything else plugs in with a small
  executable.

## Install

```sh
go install github.com/inferal-oss/ainspect/cmd/ainspect@latest
```

You need Go 1.26 or newer. On macOS, also the Xcode Command Line Tools
(`xcode-select --install`): ainspect talks to the kernel through `libproc`.

<details>
<summary>Build from source</summary>

```sh
git clone https://github.com/inferal-oss/ainspect
cd ainspect
make install        # to ~/.local/bin; PREFIX=/usr/local make install to change
```

`make help` lists the other targets.

</details>

## Quick start

```sh
ainspect             # the live view
ainspect ps          # a snapshot: every chat and its process tree
ainspect agents      # which harnesses and plugins ainspect found
ainspect burn        # what is using up your usage limits, and why
```

In the live view, select a chat and press <kbd>enter</kbd> to jump to it,
<kbd>o</kbd> to follow its log, <kbd>z</kbd> to pause it, and <kbd>?</kbd> for
every key.

## Supported harnesses

| Harness | Status | How sessions are found | Titles & metadata | Chat log |
| --- | --- | --- | :---: | :---: |
| [Claude Code](https://claude.com/claude-code) (CLI & Desktop) | ✅ Tested | session registry, `CLAUDE_CODE_SESSION_ID` | ✓ | ✓ |
| [Codex](https://github.com/openai/codex) (CLI & Desktop) | ✅ Tested | `CODEX_THREAD_ID` | ✓ | ✓ |
| [pi](https://github.com/earendil-works/pi) | ✅ Tested | `PI_SESSION_ID`, process directory | ✓ | ✓ |
| [omp](https://github.com/can1357/oh-my-pi) | 🧪 Untested | `PI_SESSION_ID`, process directory | ✓ | ✓ |
| [opencode](https://github.com/sst/opencode) | 🧪 Untested | `OPENCODE_SESSION_ID` | ✓ | — |
| [Qwen Code](https://github.com/QwenLM/qwen-code) | 🧪 Untested | session locks, `QWEN_CODE_SESSION_ID` | ✓ | ✓ |
| [Goose](https://github.com/block/goose) | 🧪 Untested | `AGENT_SESSION_ID` | ✓ | — |
| [Gemini CLI](https://github.com/google-gemini/gemini-cli) | 🧪 Untested | process directory | ✓ | — |
| [Antigravity](https://antigravity.google) | 🧪 Untested, limited | processes; `agy --conversation` | — | — |
| Anything else | 🔌 [Plugin](docs/plugins.md) | your plugin | ✓ | ✓ |

**Tested** harnesses have been verified against real installations.
**Untested** ones were built from each project's source and documentation but
haven't been run against a real installation yet. If you use one, please
[report](https://github.com/inferal-oss/ainspect/issues) what works and what
doesn't. Antigravity stores conversations as undocumented protobuf, so it's
supported at the process level only.

Not supported yet: Crush (one lock per project, no session id in commands),
Aider (a Markdown log only), and closed-source agents whose formats aren't
documented (Amp, Cursor CLI, Factory Droid). A [plugin](docs/plugins.md) can
cover any of them.

## Usage

| Command | Does |
| --- | --- |
| `ainspect` / `ainspect top` | Live view |
| `ainspect ps [-g] [-a] [--json]` | Snapshot with process trees; `-g` one line per chat, `-a` include hosts and apps |
| `ainspect goto <chat>` | Focus the chat's terminal tab or desktop window |
| `ainspect pause <chat>` / `resume` | Suspend or resume a chat, or (given a PID) a process and its children |
| `ainspect kill <chat>` / `--ended` | End what an ended chat left running (or every ended chat's), or, given a PID, one tool run |
| `ainspect pin <chat>` / `unpin` | Pin to CPUs (Linux `--cpus 0-3`; macOS: efficiency cores) |
| `ainspect guardian [--watch]` | Run the guardian without the UI |
| `ainspect guardian log` / `restore` | Review and undo what the guardian did |
| `ainspect usage [-a agent] [--json]` | Usage limits and the chats taking most of them this window |
| `ainspect burn [chat] [-a agent] [--since 3h] [--every 30s] [--report]` | Why the limits go: pace and when it changed, where it goes, which chats and agents, hints |
| `ainspect agents` | List built-in harnesses and plugins |

`<chat>` is a session ID prefix, the PID of any of its processes, or a few
words of its title.

`ainspect kill` sends SIGTERM, then SIGKILL after `--grace` (5 s), checking
each process's identity before every signal; `-n` shows what it would end.
It never ends an agent itself: a running chat's tool runs only by PID.
`ainspect goto` on an ended chat offers to reopen it (`claude --resume`) in a
new tab of the terminal you run it in (Ghostty, Terminal.app, iTerm2,
WezTerm, tmux); `-y` skips the question.

`ainspect usage` and the live view's LIMIT/H column measure each chat
against its agent's weekly limit (or its longest, if it has no weekly one).
Each chat's tokens are weighed by model list prices, then scaled so that the
window's local usage adds up to what the provider reports as used. Usage on
other machines or in other apps makes local chats look a little costlier.
Codex records its limits in its own logs. Claude's come from the endpoint
behind Claude Code's `/usage`, read with Claude Code's sign-in: from the
keychain on macOS or from `~/.claude/.credentials.json`. The live view
reads usage, and with it the keychain, only while LIMIT/H, CONTEXT 3H or a
limit or context sort is on. It reads the keychain at most once an hour,
and never again until restarted if macOS was refused. `--agent codex` (or
any other agent) keeps `usage` and `burn` from reading the others at all.
With `CLAUDE_CONFIG_DIR` set, the keychain isn't read, since its sign-in may
be another account's; only that directory's `.credentials.json` is.
ainspect never renews the token. pi, omp and
Qwen Code report usage but no limits, so their chats are compared by usage
at list price (pi and omp record their own cost). The first run reads a week of
transcripts; later ones read only what was added.

`ainspect burn` explains where the usage goes; see [below](#where-your-limits-go).

<details>
<summary>Keys in the live view</summary>

| Key | Does |
| --- | --- |
| <kbd>↑</kbd> <kbd>↓</kbd>, click, wheel | Select |
| <kbd>enter</kbd>, double-click | Go to the chat; for an ended chat, asks to reopen it in a new tab |
| <kbd>o</kbd> | Follow the chat's log; in the process pane, the process's output |
| <kbd>t</kbd> | Show subagents under their chats |
| <kbd>P</kbd> | Group by project (on by default) |
| <kbd>tab</kbd> | Switch between chats and the process pane |
| <kbd>z</kbd> | Pause or resume |
| <kbd>K</kbd> | End an ended chat's leftovers, or (in the process pane) one tool run; asks first |
| <kbd>a</kbd> | Pin or unpin |
| <kbd>s</kbd> | Scheduling columns: wait %, IPC, P-core share |
| <kbd>G</kbd> | Arm or disarm the guardian |
| <kbd>Y</kbd> | Take over from ARM's guardian until you quit, or hand back |
| <kbd>l</kbd> | Guardian view: interventions, history, log |
| <kbd>←</kbd> <kbd>→</kbd>, <kbd>c</kbd> <kbd>m</kbd> <kbd>d</kbd> <kbd>n</kbd> <kbd>p</kbd> <kbd>r</kbd>, click a header | Sort |
| <kbd>f</kbd> | Freeze row order while values keep updating |
| <kbd>/</kbd> | Filter |
| <kbd>h</kbd> | Show or hide shared hosts and desktop apps |
| <kbd>e</kbd> | Show or hide ended chats with nothing left running (hidden by default) |
| <kbd>u</kbd> | Show LIMIT/H, the chat's percent of its agent's weekly limit per hour, with the agents it spawned (off by default) |
| <kbd>w</kbd> | Show CONTEXT 3H, the chat's context size over the last three hours (off by default) |
| <kbd>+</kbd> <kbd>-</kbd> | Refresh slower or faster |
| <kbd>?</kbd> | All keys |

In a chat log: <kbd>enter</kbd> expands a group of tool calls into one line
per call, and a call into its input and output; <kbd>x</kbd> cycles all of
them; <kbd>End</kbd> follows live again.

</details>

## Where your limits go

Your weekly limit is at 63% on a Tuesday, and you didn't do anything
different. **`ainspect burn` tells you what did:** the hour the pace
stepped up, the chat behind it, and what its steps were spending on —
a chat polling its agents every minute and re-reading 250k tokens of
context each time, say — and what to do about it.

<img src="docs/burn.svg" alt="ainspect burn: Codex's weekly limit running out in hours; the chats ranked by their share of the burn, one benchmarking every crate at 56%; on the right the pace since it stepped up, what to do, where the burn goes and what changed" width="100%">

Every step re-sends the chat's whole context, so a step's cost is mostly its
context size, whatever the step does. For the last day (`--since` takes
another span or moment as you'd say it: `3h`, `5 days`, `a few weeks`,
`yesterday`, `monday`, `9am`, `dec 10`; usage is kept for 8 days), it shows:

- **Pace:** the agent's pace this week, and the hour it stepped up or down.
- **Where it goes:** the share of the burn spent re-reading context, in
  steps above 300k tokens, in steps that only waited (sleep, polling a
  process or an agent) or only read, and in repeats of a recent call.
- **Chats:** each chat counted with the agents it spawned, along with its
  goal (Codex goals) and whether that goal has a token budget.
- **Hints:** the numbers that suggest an action, such as a chat checking
  every 40 s that re-reads 240k tokens each time.

`ainspect burn <chat>` details one chat.

On a terminal it opens as a browser: a tab per agent with its limit on
top, its chats ranked by their share of the burn on the left (burning now,
then earlier), and on the right the story of what is selected, the whole
agent (pace, what to do, where the burn goes, what changed) or one chat. ←→ switch agents, `+`/`-` change the span.
It is live: it watches the transcripts and refreshes as they change (at
most every 5 seconds), and otherwise every five minutes for the limits
and the span moving with the time. Where the transcripts can't be watched
(a plugin's), it refreshes every minute. `--every 30s` refreshes on that
schedule alone, without watching. `--report` prints the report instead,
as do `--json` and output that isn't a terminal.

## Guardian

The guardian watches memory pressure (and where it's heading) and CPU
saturation, and steps in early. It is armed by default; <kbd>G</kbd> toggles
it, and the interface turns green while it's armed, then yellow, orange and
red as things get worse.

| Level | When | What it does |
| --- | --- | --- |
| Elevated | ≤ 20% free, kernel warning, or out of memory within 5 min at the current rate | Notifies you |
| High | ≤ 12% free, or out of memory within 2 min | Deprioritizes the fastest-growing tool run |
| Critical | ≤ 6% free, kernel critical, or out of memory within 30 s | Pauses the fastest-growing tool run, or the largest one if nothing grows |
| CPU | ≥ 95% busy for 15 s, mostly agents | Deprioritizes the heaviest tool run |

Leftovers of ended chats go first: at High or Critical, the largest one
using 256 MB or more is paused before anything in a live chat, and under CPU
saturation they're deprioritized first. Nobody is waiting on them, and like
everything the guardian does, it's undone once memory recovers.

- A **tool run** is what an agent started, such as `bash -lc cargo build`
  and everything below it. Agents themselves, desktop apps and the terminal
  running ainspect are never touched.
- Every alert names the processes driving memory, agent or not, and when the
  guardian doesn't act it says why.
- Once memory has been back to normal for a minute, it resumes what it paused
  and restores what it deprioritized. A run that blows up again after being
  resumed stays paused until you decide.
- It never acts on unknown readings, records only processes it stopped itself
  (a job you paused stays yours), re-checks each process's identity right
  before signalling it, journals each action before taking it, and takes at
  most 12 actions an hour.
- Quitting `ainspect top` while interventions are in effect asks whether to
  restore them. The headless `ainspect guardian` restores them when it stops
  (`--keep-on-exit` to leave them).
- Running alongside [ARM](https://getarm.org)'s host guardian: when ARM's
  backend is running with its guardian acting, ainspect leaves the processes
  ARM is acting on, and pressure notifications, to it, and keeps to agent tool
  runs ARM hasn't taken on. Press <kbd>Y</kbd> (or start with
  `--take-over-arm`) to have ARM's guardian hold its steps while ainspect
  runs, through `arm guardian yield`. ARM keeps undoing what it did earlier
  and takes over again the moment ainspect quits, crashes or is disarmed;
  nothing restarts and ARM's configuration is untouched.
- Everything goes to `~/Library/Logs/ainspect/guardian.jsonl`
  (`$XDG_STATE_HOME/ainspect/` on Linux) and can be undone from the guardian
  view or with `ainspect guardian restore`.
- Deprioritizing uses macOS's background policy, which is fully reversible.
  On Linux it renices to 19, which only root can undo.

## How it works

<details>
<summary>Attributing processes to chats</summary>

Each harness tells ainspect how to recognise its sessions: the environment
variable it sets on the commands it runs (`CODEX_THREAD_ID`,
`PI_SESSION_ID`, …), its session registry or lock files, and its shared
server or app processes. Everything else follows the process tree.

macOS hides the environment of Apple's own binaries (`/bin/zsh`,
`/usr/bin/make`…), so a process whose environment can't be read joins the
chat found among its children; a readable environment without the variable
keeps your own shells out. As a last resort a tool run is matched to a
session by working directory, and marked `◌`.

Titles, models, token counts and transcripts come from each harness's own
files and databases, opened read-only. ainspect reads only the session
variables from other processes' environments, sends nothing over the network
except, while usage limits are shown, one request every few minutes for
your Claude account's usage limits, with Claude Code's own sign-in, and acts on processes only when you, or the armed
guardian, ask it to.

</details>

## Plugins

Using a harness ainspect doesn't know? Write a plugin: an executable named
`ainspect-agent-<name>` that prints its sessions as JSON. That agent then gets
everything the built-in ones do. See **[docs/plugins.md](docs/plugins.md)** for
the protocol and [`examples/plugins`](examples/plugins) for a working example.

## Platform support

macOS (Apple silicon and Intel) is the primary platform. Linux supports
everything except:

| | macOS | Linux |
| --- | --- | --- |
| Network per process | ✓ (`nettop`) | not yet |
| IPC, P-core share | ✓ | not yet |
| Pinning | efficiency cores only | any CPUs |
| Undoing deprioritize | ✓ | needs root |
| Opening desktop chats | ✓ | — |

## Contributing

Reports from people using the untested harnesses are the most valuable
contribution right now. To work on ainspect:

```sh
make check        # gofmt, go vet for macOS and Linux, tests
make build        # ./bin/ainspect
make screenshot   # regenerate the screenshots in docs/
```

## License

[Apache License 2.0](LICENSE)
