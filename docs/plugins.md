# Writing an agent plugin

ainspect understands Claude Code and Codex out of the box. For any other
agent harness, including your own, write a small **plugin**: an executable
that tells ainspect about the harness's sessions. Once it's installed, your
agent's chats get everything the built-in ones do: per-chat CPU, memory,
disk and network, the guardian, pause and pin, chat logs, subagents,
project grouping and "go to chat".

A plugin is usually a few dozen lines in whatever language you like. There
is a complete example in [`examples/plugins/ainspect-agent-example`](../examples/plugins/ainspect-agent-example).

## How ainspect finds plugins

A plugin is any executable named `ainspect-agent-<name>`, looked up in:

1. the directories in `$AINSPECT_PLUGIN_PATH` (colon-separated),
2. `$XDG_CONFIG_HOME/ainspect/agents` (by default `~/.config/ainspect/agents`),
3. every directory on `$PATH`.

The first one found for a given name wins. Check what ainspect sees with:

```sh
ainspect agents
```

```
AGENT    SOURCE                                         STATUS
claude   built in                                       ~/.claude
codex    built in                                       ~/.codex
example  ~/.config/ainspect/agents/ainspect-agent-example  ok · 2 sessions · env EXAMPLE_SESSION_ID
```

A plugin that fails to describe itself is listed with the error and ignored.

## The protocol

ainspect runs your plugin with a single argument and reads JSON from its
standard output. Anything on standard error is shown to the user if the
call fails. `AINSPECT_PROTOCOL` is set to the protocol version (currently `1`).

| Argument | When | Timeout |
| --- | --- | --- |
| `describe` | once, when ainspect starts | 5 s |
| `sessions` | every 2 s or so, in the background | 3 s |
| `usage <since>` | every 10 s or so, if `describe` has `"usage": true` | 10 s |
| `limits` | every 10 s or so, if `describe` has `"limits": true` | 10 s |

A slow `sessions` call never stalls the display; ainspect keeps using the
last answer until a new one arrives.

### `describe`

Static facts about your harness.

```json
{
  "protocol": 1,
  "name": "example",
  "display": "Example Agent",
  "color": "#b48ead",
  "session_env": ["EXAMPLE_SESSION_ID"],
  "hosts": [
    { "exe": "example-server", "label": "example server" },
    { "path_contains": "/Example.app/", "kind": "app", "label": "Example.app" }
  ],
  "resume": ["example", "--resume", "{id}"],
  "usage": true,
  "limits": true
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `protocol` | yes | Must be `1`. |
| `name` | yes | Short agent name shown in the AGENT column. No spaces or colons. A plugin named like a built-in harness (`pi`, `gemini`, …) replaces it, for when a harness changes its format before ainspect catches up. |
| `display` | | Longer name, used for "shown in …" (defaults to `name`). |
| `color` | | Hex colour for the agent's name. |
| `session_env` | | Environment variables your harness sets, **to the session ID**, in every process it starts for a session. This is the most important field; see below. |
| `hosts` | | Processes that serve several sessions at once. Match by executable name (`exe`) or a substring of its path (`path_contains`). `kind` is `host` (one process tree, the default) or `app` (a desktop app, all its processes grouped). |
| `resume` | | The command that reopens an ended session, with `{id}` replaced by its ID. ainspect offers to run it in a new terminal tab, in the session's `cwd`. |
| `usage`, `limits` | | Your plugin answers `usage` and `limits` (see below). |

#### Why `session_env` matters

This is how ainspect knows that a `cargo build` three levels deep belongs to
your session, even after it has daemonised and lost its parent. If your
harness can set an environment variable on the commands it runs, do it:

```python
env = dict(os.environ, EXAMPLE_SESSION_ID=session.id)
subprocess.run(cmd, env=env)
```

Without it, ainspect still attributes everything below a session's `pid`
(see below) through the process tree.

### `sessions`

The sessions that are live right now.

```json
{
  "sessions": [
    {
      "id": "7f3a9c",
      "pid": 41872,
      "title": "Fix the flaky integration test",
      "cwd": "/Users/me/src/app",
      "status": "busy",
      "model": "my-model-large",
      "tokens": 182000,
      "updated_at": "2026-12-12T18:04:05Z",
      "transcript": { "path": "/Users/me/.example/7f3a9c.jsonl", "format": "ainspect" },
      "goto": { "url": "example://session/7f3a9c" },
      "subagents": [
        { "id": "s1", "name": "test-runner", "type": "worker",
          "description": "run the suite", "running": true,
          "updated_at": "2026-12-12T18:04:01Z" }
      ]
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `id` | **Required.** Unique per session; the value of your `session_env` variable. |
| `pid` | The agent's own process, if the session has one. It and everything below it belong to the session, and the guardian never pauses it, only the tool runs it starts. |
| `title`, `cwd`, `status`, `model`, `tokens` | Shown in the UI. `cwd` is also used to group chats by project. |
| `updated_at` | Last activity (RFC 3339). |
| `parent_id` | For subagents that run as sessions of their own: the session that spawned them. They appear under it when subagents are shown (`t`). |
| `transcript` | The session's log, for following it live (`o`). `format` is `ainspect` (below, the default), `claude` or `codex`. |
| `goto` | How to bring the session to the front: `{"url": "…"}` is opened with `open`/`xdg-open`; `{"command": ["…"]}` is run as is. Without it, ainspect focuses the terminal tab the session's `pid` runs in. |
| `subagents` | Agents running inside the session, listed under it. |
| `ended` | The agent has exited but processes it started still run. Usually not needed: see below. |

Every session you return is listed, even when none of its processes is
running, so return only the sessions that are actually live.

#### Ended sessions

When an agent exits, commands it started (dev servers, watchers, builds) may
keep running. ainspect marks such a session *ended*, lists what it left
behind, and offers to end the leftovers or resume the session. It works
this out by itself once no process of your harness is alive at all: no
session `pid` and nothing matching `hosts`. While some are, a leftover
can't be told from a command that merely detached, so nothing is marked.
If your harness knows better (it keeps a registry of live sessions, say),
keep returning the session with `"ended": true` while its processes remain.

### `usage` and `limits`

Optional. With them, your sessions show up in `ainspect usage`, `ainspect
burn` and the live view's LIMIT/H and CONTEXT 3H columns. `usage` gets an RFC 3339 time as its
second argument and returns the token usage since then. Entries may be per
request or summed (per session, model and minute, say). Keep it cheap: it
is asked often, for up to a week back.

```json
{
  "usage": [
    {"session": "s1", "time": "2026-12-12T18:00:00Z", "model": "example-large",
     "input": 1200, "cache_write": 0, "cache_read": 48000, "output": 900,
     "context": 49200, "context_window": 200000}
  ]
}
```

| Field | Meaning |
| --- | --- |
| `session` | The session ID. Count a subagent's usage to the session that spawned it. |
| `input` | Input tokens, **excluding** cached ones. |
| `cache_write`, `cache_read` | Cached input tokens written and read. |
| `output` | Output tokens, reasoning included. |
| `cost` | Optional: your own weight for the entry. Without it, ainspect weighs tokens by model list prices; only the ratios matter. |
| `context`, `context_window` | Optional: tokens in the session's context at this request, and the model's limit. |
| `parent` | Optional: the session that spawned this one, for a subagent. `ainspect burn` counts it toward that session's family. |
| `steps` | Optional: how many requests to the model the entry covers (one when left out). |
| `kind` | Optional: what the steps did, by the tools they called: `run`, `edit`, `read` (only looked), `agents`, `wait` (only slept or polled) or `reply` (no tool). `ainspect burn` uses it to show where the burn goes. |
| `repeats` | Optional: how many of the steps repeated a call the session made shortly before. |

`limits` returns the account's limits as your provider states them. Report
whichever you have; ainspect measures sessions against the weekly one, or
the longest it finds.

```json
{
  "limits": [
    {"name": "weekly", "window_seconds": 604800, "resets_at": "2026-12-18T16:00:00Z", "used_pct": 62},
    {"name": "weekly large", "window_seconds": 604800, "resets_at": "2026-12-18T16:00:00Z", "used_pct": 40, "model": "large"}
  ]
}
```

| Field | Meaning |
| --- | --- |
| `name` | Shown as is: `weekly`, `5h`, … |
| `window_seconds` | How often the limit refills. Without it the limit is shown but not split by session. |
| `resets_at` | When the current window ends. |
| `used_pct` | How much of it is used, 0 to 100. |
| `model` | The limit counts only models whose name contains this. |
| `external` | The limit is spent outside your sessions (other apps): shown, not split by session. |
| `account` | Optional: the account the limit belongs to, when a plugin reports several (default: the plugin's name). Limits are kept per account and name. |

### Transcript format

If your harness keeps a log in its own format, either convert it or have
your plugin point at a file in ainspect's format: JSON Lines, one entry per
line, appended as the session goes.

```json
{"time":"2026-12-12T18:00:00Z","kind":"user","text":"The integration test is flaky"}
{"time":"2026-12-12T18:00:04Z","kind":"assistant","text":"Let me run it a few times."}
{"time":"2026-12-12T18:00:05Z","kind":"tool","title":"shell","text":"go test -count=20 ./integration","call_id":"c1"}
{"time":"2026-12-12T18:01:10Z","kind":"result","text":"--- FAIL: TestUpload (3 of 20)","call_id":"c1","error":true}
```

| Field | Meaning |
| --- | --- |
| `time` | RFC 3339 timestamp. |
| `kind` | `user`, `assistant`, `tool` (a tool call), `result` (its output) or `reasoning`. |
| `title` | The tool's name, for `tool` entries. |
| `text` | The message, the tool's input, or its output. |
| `call_id` | Pairs a `tool` entry with its `result`. |
| `error` | Marks a failed `result`. |

Consecutive tool calls are folded into one expandable line in the chat log.
Lines ainspect doesn't understand are skipped, so the format can grow.

## Testing your plugin

1. Run it by hand: `./ainspect-agent-example describe` and `… sessions`
   should print valid JSON.
2. Point ainspect at it without installing it:
   `AINSPECT_PLUGIN_PATH=$PWD ainspect agents`.
3. Start a session of your agent and run `ainspect ps`; your session should
   be listed with its processes.

## Compatibility

The protocol is versioned. New optional fields may be added to version 1;
ainspect ignores fields it doesn't know, and your plugin should too.
