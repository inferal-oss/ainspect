# ainspect

**A `top` for AI coding agents.** See which Claude Code and Codex chats are
eating your CPU, memory, disk and network, jump straight to them, and stop a
runaway build before it freezes your machine.

```sh
go install github.com/inferal-oss/ainspect/cmd/ainspect@latest
ainspect
```

---

Agents run builds, test suites and dev servers on your machine, often several
chats at once. `top` shows you a wall of `node`, `zsh` and `rustc`;
**ainspect shows you which conversation started each of them.**

- **Per-chat resource use**: CPU, memory, disk and network for every Claude
  Code session and Codex thread, including everything they spawned, with
  live history graphs.
- **Guardian**: notices when memory or CPU is heading toward a freeze, names
  the offender, and deprioritizes or pauses the agent's tool run responsible,
  while the machine is still usable. Everything is logged and reversible.
- **Jump to the chat**: focus the exact terminal tab (Ghostty, Terminal.app,
  iTerm2, WezTerm, tmux) or open the conversation in Claude or Codex Desktop.
- **Follow a chat live**: read its transcript as it happens, with tool calls
  folded into expandable groups, or tail a process's output.
- **Subagents and projects**: see the subagents each chat spawned and group
  chats by repository (git worktrees included).
- **Any harness**: other agents plug in through a small executable that
  reports their sessions ([docs/plugins.md](docs/plugins.md)).
- **Pause, resume and pin** a chat or any process tree; see run-queue wait,
  instructions per cycle and performance-core share to spot contention.

## Install

ainspect is a single binary. It needs Go 1.26 or newer; on macOS, also the Xcode
Command Line Tools (`xcode-select --install`), since it talks to the kernel
through `libproc`.

```sh
go install github.com/inferal-oss/ainspect/cmd/ainspect@latest
```

Or build from source:

```sh
git clone https://github.com/inferal-oss/ainspect
cd ainspect
make install        # builds and copies to ~/.local/bin (PREFIX=/usr/local to change)
```

`make help` lists the other targets (`build`, `test`, `check`, `linux`, …).

## Usage

```sh
ainspect                 # live view (same as `ainspect top`)
ainspect ps              # one snapshot: every chat and its process tree
ainspect ps -g           # one line per chat; -a adds shared hosts and apps; --json for scripts
ainspect goto <chat>     # focus a chat's terminal tab or desktop window
ainspect pause <chat>    # suspend a chat (or `<pid>`: a process and its children)
ainspect resume <chat>
ainspect pin <chat>      # macOS: move to efficiency cores; Linux: --cpus 0-3
ainspect unpin <chat>
ainspect guardian        # run the guardian without the UI (--watch to only observe)
ainspect guardian log    # what the guardian saw and did
ainspect guardian restore --all
ainspect agents          # built-in agents and plugins found
```

`<chat>` is a session or thread ID prefix, the PID of any of its processes,
or a few words from its title.

### The live view

| Key | Does |
| --- | --- |
| `↑` `↓` · click · wheel | Select a chat |
| `enter` · double-click | Go to the chat: its terminal tab or desktop window |
| `o` | Follow the chat's log; in the process pane, the process's output |
| `t` | Show subagents under their chats |
| `P` | Group chats by project (on by default) |
| `tab` | Switch between chats and the process pane |
| `z` | Pause or resume the chat (or the selected process and its children) |
| `a` | Pin or unpin |
| `s` | Scheduling columns: wait %, IPC, P-core share |
| `G` | Arm or disarm the guardian (armed by default) |
| `l` | Guardian view: interventions to restore, and its log |
| `←` `→` · `c m d n p r` · click a header | Sort |
| `f` | Freeze row order while the numbers keep updating |
| `/` · `h` | Filter · show or hide shared hosts and desktop apps |
| `?` | All keys |

In a chat log, `↑` `↓` select tool calls, `enter` expands a group into one
line per call and a call into its input and output, and `x` cycles all of
them between collapsed, headlines and expanded. `End` follows live again.

## Guardian

The guardian watches memory pressure (and where it's heading) and CPU
saturation, and steps in early:

| Level | When | What it does |
| --- | --- | --- |
| elevated | ≤ 20% free, kernel warning, or out of memory within 5 min at the current rate | Notifies you |
| high | ≤ 12% free, or out of memory within 2 min | Deprioritizes the fastest-growing tool run |
| critical | ≤ 6% free, kernel critical, or out of memory within 30 s | Pauses the fastest-growing tool run, or, if nothing is growing, the largest one |
| CPU | ≥ 95% busy for 15 s, mostly agents | Deprioritizes the heaviest tool run |

- A **tool run** is what an agent started, such as `bash -lc cargo build`
  and everything under it. The agents themselves, desktop apps and the
  terminal running ainspect are never touched.
- Every alert names the processes driving memory, agent or not. When the
  guardian doesn't act, it says why.
- Everything is logged to `~/Library/Logs/ainspect/guardian.jsonl`
  (`$XDG_STATE_HOME/ainspect/` on Linux) and can be undone from the guardian
  view (`l`) or with `ainspect guardian restore`. Restored processes are left
  alone for 10 minutes.
- On macOS, deprioritizing uses the background policy, which throttles CPU,
  disk and network and is fully reversible. On Linux it renices to 19, which
  only root can undo.

The interface turns green while the guardian is armed, then yellow, orange
and red as things get worse.

## How it works

ainspect works out which chat each process belongs to from what the agents
leave behind:

- Claude Code keeps a registry of live sessions in `~/.claude/sessions`.
- Both agents tag the tools they run with `CLAUDE_CODE_SESSION_ID` or
  `CODEX_THREAD_ID`, which ainspect reads from the process environment.
- Everything else follows the process tree. macOS hides the environment of
  Apple's own binaries (`/bin/zsh`, `/usr/bin/make`…), so a shell joins the
  chat found among its children; as a last resort a Codex tool run is matched
  by working directory, and marked `◌`.

Titles, models and token counts come from Claude's transcripts and Codex's
state database, read-only. ainspect reads only those two environment
variables from other processes, never sends anything over the network, and
only acts on processes when you, or the armed guardian, ask it to.

### Other agents: plugins

Using a different harness, or your own? Write a small plugin, an
executable named `ainspect-agent-<name>` that prints its sessions as JSON,
and that agent gets everything Claude Code and Codex get. See
**[docs/plugins.md](docs/plugins.md)** for the protocol and
[`examples/plugins`](examples/plugins) for a working example;
`ainspect agents` lists what ainspect has found.

### Platform support

macOS (Apple silicon and Intel) is the primary platform. Linux works for
everything except:

| | macOS | Linux |
| --- | --- | --- |
| CPU, memory, disk | ✓ | ✓ |
| Network per process | ✓ (`nettop`) | not yet |
| IPC, P-core share | ✓ | not yet |
| Pinning | efficiency cores only (no affinity API) | any CPUs |
| Undoing deprioritize | ✓ | needs root |
| Going to a desktop chat | ✓ | — |

## Development

```sh
make check   # gofmt, go vet (macOS and Linux), tests
make build   # ./bin/ainspect
make linux   # cross-compile ./bin/ainspect-linux-amd64
```

Some tests read the live system (they skip themselves when there are no
agents running); a few developer diagnostics run only with `AINSPECT_DIAG=1`.

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
