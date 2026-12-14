// Package harness defines what ainspect needs to know about an agent
// harness (Claude Code, Codex, a plugin, …) to attribute processes to its
// sessions and describe them.
//
// The monitor only talks to harnesses through these interfaces, so each
// harness is a small, separately testable package and the monitor can be
// tested with in-memory fakes.
package harness

import (
	"context"
	"time"
)

// Harness is an agent harness ainspect understands.
//
// Every sample, the monitor calls Sync with the process table, attributes
// processes using SessionEnv, the live sessions' root PIDs and Host, then
// calls Describe for the sessions that turned up.
type Harness interface {
	// Name is the short agent name shown in the UI ("claude", "codex").
	// Session keys are "<name>:<session id>".
	Name() string

	// SessionEnv lists environment variables the harness sets, to the
	// session ID, in the processes it starts for a session.
	SessionEnv() []string

	// Host recognises the harness's shared processes (a server hosting
	// many sessions, a desktop app), or returns nil.
	Host(p Process) *Host

	// Sync is called at the start of every sample. It returns the sessions
	// the harness knows to be live; those with RootPID set own that process
	// and everything below it.
	Sync(ctx context.Context, procs map[int]Process) []Session

	// Describe returns metadata for sessions seen this sample, by ID. IDs
	// include sessions known only from a process's environment. Missing
	// IDs keep defaults.
	Describe(ctx context.Context, ids []string) map[string]Session
}

// CWDSessions is implemented by harnesses whose shared hosts run tool
// processes that may carry no readable session ID (on macOS, Apple
// binaries hide their environment). A tool run under such a host whose
// working directory lies inside exactly one recent session's directory is
// attributed to it, marked as inferred.
type CWDSessions interface {
	RecentSessions(ctx context.Context, within time.Duration) []RecentSession
}

// RecentSession is a recently active session with its working directory.
type RecentSession struct {
	ID        string
	CWD       string
	CreatedAt time.Time
}

// Colored is implemented by harnesses with their own UI colour.
type Colored interface {
	Color() string // e.g. "#e5c07b"
}

// Process is what a harness may inspect about a process. Only processes
// owned by the current user, with readable details, are included.
type Process struct {
	PID, PPID int
	Start     time.Time
	Exe       string
	Args      []string
}

// Host kinds.
const (
	KindHost = "host" // one process tree serving several sessions
	KindApp  = "app"  // a desktop app's processes, grouped as one
)

// Host describes a shared process.
type Host struct {
	Kind  string // KindHost or KindApp
	Label string
	Goto  *Goto // how to bring it to the front, if known
}

// Session is what a harness knows about one session (chat, thread).
type Session struct {
	ID string
	// RootPID is the agent's own process, when the session has one (Claude
	// Code, most plugins). Everything below it belongs to the session.
	RootPID int

	Title     string
	CWD       string
	Status    string
	Model     string
	Tokens    int64
	UpdatedAt time.Time

	// Desktop marks a session shown in a desktop app, named DesktopName.
	// Sessions without a terminal and with a Goto are treated as desktop
	// sessions too.
	Desktop     bool
	DesktopName string
	Goto        *Goto
	Transcript  Transcript

	ParentID  string // the spawning session, for subagents that are sessions
	Subagents []Subagent

	// ListIdle keeps the session listed even when no process belongs to it.
	ListIdle bool

	// Ended marks a session whose agent process has exited while processes
	// it started still run: leftovers nobody is waiting on.
	Ended bool
}

// Resumer is implemented by harnesses that can reopen an ended session in
// a terminal.
type Resumer interface {
	// ResumeCommand is the command that reopens session id in its working
	// directory, e.g. ["claude", "--resume", id].
	ResumeCommand(id string) []string
}

// UsageReporter is implemented by harnesses that know what their sessions
// consumed. The monitor weighs, attributes and calibrates it against the
// harness's limits; the harness only reports.
type UsageReporter interface {
	// Usage returns consumption since the given time. Events may be
	// aggregated (one per session, model and minute, say).
	Usage(ctx context.Context, since time.Time) []UsageEvent
}

// UsageEvent is consumption by one session at one time: one step (a
// request to the model), or several summed. Input excludes cached input;
// CacheWrite and CacheRead count it.
type UsageEvent struct {
	Session string // session ID
	// Parent is the session that spawned this one, for subagents; the
	// monitor sums usage up each family.
	Parent                               string
	Time                                 time.Time
	Model                                string
	Input, CacheWrite, CacheRead, Output int64
	// Cost is the harness's own weight for the event, when it knows one.
	// Without it, usage is weighed by model list prices.
	Cost float64
	// Context is how many tokens the session's context held at the
	// event's request, and ContextWindow the model's limit (zero when
	// unknown).
	Context, ContextWindow int64

	// Steps is how many requests the event covers (one when zero), Kind
	// what they did (Step* constants; empty when unknown), and Repeats how
	// many repeated an action the session took shortly before.
	Steps   int64
	Kind    string
	Repeats int64
	// ContextTotal sums Context over the steps, for their average, and
	// Large marks steps whose context exceeded usage.LargeContext. The
	// monitor sets both when it aggregates; harnesses leave them zero.
	ContextTotal int64
	Large        bool
}

// Step kinds: what a request to the model did, by the tools it called.
const (
	StepRun    = "run"    // ran a command other than below
	StepEdit   = "edit"   // changed files
	StepRead   = "read"   // only looked: read, searched, listed
	StepAgents = "agents" // spawned or messaged agents
	StepWait   = "wait"   // only waited: slept, polled a process or agent
	StepReply  = "reply"  // called no tool: answered or thought
)

// Goal is an autonomous objective a session pursues (Codex goals).
type Goal struct {
	Status    string // "active", "paused", "blocked", "complete", …
	Budget    int64  // token budget; zero for none
	Used      int64  // tokens used toward it
	Running   time.Duration
	UpdatedAt time.Time
}

// GoalReporter is implemented by harnesses whose sessions pursue goals.
type GoalReporter interface {
	// Goals returns the goals by session ID.
	Goals(ctx context.Context) map[string]Goal
}

// UsageWatcher is implemented by usage reporters that read local files,
// so a viewer can refresh when they change instead of polling.
type UsageWatcher interface {
	// UsagePaths lists what to watch: the directories new logs appear in
	// and the logs being written now.
	UsagePaths() []string
}

// LimitReporter is implemented by harnesses that know their account's
// usage limits.
type LimitReporter interface {
	// Limits reports the limits as the provider states them. err explains
	// why they are unavailable (not enabled, credentials expired, …).
	Limits(ctx context.Context) ([]Limit, error)
}

// Limit is one usage limit: a share of a budget that refills every Window.
type Limit struct {
	Account string // limits are per account; harnesses on one account share them
	Name    string // "weekly", "5h", "weekly opus", …
	// Window is the limit's period; zero when unknown, which leaves the
	// limit shown but not split by session.
	Window   time.Duration
	ResetsAt time.Time
	// Model restricts the limit to models whose name contains it ("opus");
	// empty counts every model.
	Model string
	// External marks a limit consumed outside the harness's sessions
	// (other apps): shown, never split by session.
	External bool
	Points   []LimitPoint // used share over time, oldest first; at least one
}

// LimitPoint is a limit's used share at a moment.
type LimitPoint struct {
	Time    time.Time
	UsedPct float64 // 0–100
}

// Transcript points at a session's log.
type Transcript struct {
	Path   string
	Format string // "claude", "codex" or "ainspect"
}

// Goto says how to bring a session to the front: a URL to open, or a
// command to run.
type Goto struct {
	URL     string   `json:"url"`
	Command []string `json:"command"`
}

// Subagent is an agent a session spawned that has no session of its own
// in ainspect (it runs inside its parent, or isn't running).
type Subagent struct {
	ID          string
	Name        string
	Type        string
	Description string
	Running     bool
	UpdatedAt   time.Time
	Transcript  string
}
