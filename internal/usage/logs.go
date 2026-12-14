// Package usage attributes an account's usage limits to the sessions
// consuming them. Harnesses report usage and limits (harness.UsageReporter,
// harness.LimitReporter); this package weighs the usage, calibrates it
// against the limits and says how much of each limit every session takes.
package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// Keep is how far back usage is kept: a weekly window and a day's margin.
const Keep = 8 * 24 * time.Hour

// Parser reads one log line. state is the file's carry-over between lines
// (the last message ID, a running total), owned by the parser. It returns
// the line's usage, if any (Session is filled in by Logs), and any limits
// the line reports, each with a single point.
type Parser func(line []byte, state *string) (*harness.UsageEvent, []harness.Limit)

// Logs follows a harness's append-only session logs and keeps the usage
// they record per minute, cached on disk so a restart reads only what was
// appended since. Logs can be gigabytes; the first scan is the slow one.
type Logs struct {
	name    string
	path    string
	version int

	mu     sync.Mutex
	files  map[string]*logFile
	limits map[string]*harness.Limit // by account and name
	dirty  bool
}

type logFile struct {
	Session string   `json:"session"`
	Parent  string   `json:"parent,omitempty"`
	Ino     uint64   `json:"ino"`
	Offset  int64    `json:"offset"`
	State   string   `json:"state,omitempty"`
	Buckets []bucket `json:"buckets,omitempty"`

	pending *harness.UsageEvent // the step the parser holds open, not yet in Buckets
}

// bucket is one minute of one file's steps of one model and kind, with
// large-context steps apart.
type bucket struct {
	Minute int64   `json:"m"` // unix minute
	Model  string  `json:"model,omitempty"`
	Kind   string  `json:"k,omitempty"`
	Large  bool    `json:"l,omitempty"`
	Steps  int64   `json:"s,omitempty"`
	Reps   int64   `json:"r,omitempty"`
	CtxT   int64   `json:"ct,omitempty"`
	In     int64   `json:"in,omitempty"`
	Write  int64   `json:"cw,omitempty"`
	Read   int64   `json:"cr,omitempty"`
	Out    int64   `json:"out,omitempty"`
	Cost   float64 `json:"cost,omitempty"`
	Ctx    int64   `json:"ctx,omitempty"` // context at the minute's latest request
	Win    int64   `json:"win,omitempty"`
}

type cache struct {
	Version int                       `json:"version"`
	Files   map[string]*logFile       `json:"files"`
	Limits  map[string]*harness.Limit `json:"limits"`
}

// OpenLogs opens the cache named name. Each parser version keeps its own
// file, so ainspect builds running side by side don't discard each
// other's.
func OpenLogs(name string, version int) *Logs {
	l := &Logs{name: name, path: filepath.Join(cacheDir(), fmt.Sprintf("%s-v%d.json", name, version)), version: version,
		files: map[string]*logFile{}, limits: map[string]*harness.Limit{}}
	for v := 1; v < version; v++ { // older parsers' caches are of no more use
		_ = os.Remove(filepath.Join(cacheDir(), fmt.Sprintf("%s-v%d.json", name, v)))
	}
	if b, err := os.ReadFile(l.path); err == nil {
		var c cache
		if json.Unmarshal(b, &c) == nil && c.Version == version {
			if c.Files != nil {
				l.files = c.Files
			}
			if c.Limits != nil {
				l.limits = c.Limits
			}
		}
	}
	return l
}

// cacheDir is ~/Library/Caches/ainspect/usage on macOS and
// $XDG_CACHE_HOME/ainspect/usage elsewhere.
func cacheDir() string {
	if runtime.GOOS != "darwin" {
		if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
			return filepath.Join(d, "ainspect", "usage")
		}
	}
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "ainspect", "usage")
}

// progressHook, if set, is told what is being read (SetProgress).
var progressHook atomic.Pointer[func(string)]

// SetProgress has fn told what is being read, until it is set to nil.
func SetProgress(fn func(string)) {
	if fn == nil {
		progressHook.Store(nil)
		return
	}
	progressHook.Store(&fn)
}

func progress(s string) {
	if fn := progressHook.Load(); fn != nil {
		(*fn)(s)
	}
}

func megabytes(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
}

// Update reads what was appended to each of the source's paths since the
// last update. A file that was replaced or truncated is read again from
// the start.
func (l *Logs) Update(paths []string, src Source) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// What there is to read, for progress: a first run reads gigabytes.
	var todo, done int64
	sizes := make([]int64, len(paths))
	for i, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			sizes[i] = fi.Size()
			if f := l.files[p]; f != nil && fi.Size() >= f.Offset {
				sizes[i] -= f.Offset
			}
			todo += sizes[i]
		}
	}
	for i, p := range paths {
		if todo > 1<<20 {
			progress(fmt.Sprintf("%s transcripts: %s of %s (%.0f%%), file %d of %d",
				l.name, megabytes(done), megabytes(todo), 100*float64(done)/float64(todo), i+1, len(paths)))
		}
		done += sizes[i]
		if l.update(p, src) {
			l.dirty = true
		}
		if f := l.files[p]; f != nil && src.Pending != nil && f.State != "" {
			f.pending = src.Pending(f.State)
		}
	}
}

func (l *Logs) update(path string, src Source) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	var ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = uint64(st.Ino)
	}
	f := l.files[path]
	if f == nil || f.Ino != ino || fi.Size() < f.Offset {
		f = &logFile{Session: src.Session(path), Ino: ino}
		if src.Parent != nil {
			f.Parent = src.Parent(path)
		}
		l.files[path] = f
	}
	if fi.Size() == f.Offset {
		return false
	}
	fh, err := os.Open(path)
	if err != nil {
		return false
	}
	defer fh.Close()
	if _, err := fh.Seek(f.Offset, io.SeekStart); err != nil {
		return false
	}
	r := bufio.NewReaderSize(fh, 1<<20)
	var long []byte
	for {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long, line...)
			continue
		}
		if err != nil {
			break // a partial last line waits for the next update
		}
		n := int64(len(long) + len(line))
		if long != nil {
			line = append(long, line...)
			long = nil
		}
		f.Offset += n
		ev, lims := src.Parse(bytes.TrimSpace(line), &f.State)
		if ev != nil {
			if ev.Parent != "" {
				f.Parent = ev.Parent
			}
			f.add(*ev)
		}
		for _, lim := range lims {
			l.observe(lim)
		}
	}
	return true
}

func (f *logFile) add(e harness.UsageEvent) {
	if e.Input+e.CacheWrite+e.CacheRead+e.Output == 0 && e.Steps == 0 && e.Cost == 0 {
		return // carried only the parent
	}
	steps := max(e.Steps, 1)
	large := e.Context > LargeContext
	m := e.Time.Unix() / 60
	for i := len(f.Buckets) - 1; i >= 0 && f.Buckets[i].Minute == m; i-- {
		if b := &f.Buckets[i]; b.Model == e.Model && b.Kind == e.Kind && b.Large == large {
			b.In, b.Write, b.Read, b.Out, b.Cost = b.In+e.Input, b.Write+e.CacheWrite, b.Read+e.CacheRead, b.Out+e.Output, b.Cost+e.Cost
			b.Steps, b.Reps, b.CtxT = b.Steps+steps, b.Reps+e.Repeats, b.CtxT+e.Context*steps
			if e.Context > 0 {
				b.Ctx, b.Win = e.Context, e.ContextWindow
			}
			return
		}
	}
	f.Buckets = append(f.Buckets, bucket{Minute: m, Model: e.Model, Kind: e.Kind, Large: large, Steps: steps, Reps: e.Repeats,
		CtxT: e.Context * steps, In: e.Input, Write: e.CacheWrite, Read: e.CacheRead, Out: e.Output, Cost: e.Cost,
		Ctx: e.Context, Win: e.ContextWindow})
}

// observe records a limit observation, keeping runs of an unchanged value
// as their first and last points.
func (l *Logs) observe(o harness.Limit) {
	if len(o.Points) == 0 {
		return
	}
	k := o.Account + "\x00" + o.Name
	cur := l.limits[k]
	if cur == nil {
		cp := o
		cp.Points = slices.Clone(o.Points)
		l.limits[k] = &cp
		return
	}
	p := o.Points[0]
	last := cur.Points[len(cur.Points)-1]
	if p.Time.After(last.Time) {
		cur.Window, cur.ResetsAt, cur.Model, cur.External = o.Window, o.ResetsAt, o.Model, o.External
	}
	cur.Points = addPoint(cur.Points, p)
}

// addPoint inserts p in time order, keeping a run of equal values as its
// first and last points.
func addPoint(ps []harness.LimitPoint, p harness.LimitPoint) []harness.LimitPoint {
	i := sort.Search(len(ps), func(i int) bool { return ps[i].Time.After(p.Time) })
	if i >= 2 && ps[i-1].UsedPct == p.UsedPct && ps[i-2].UsedPct == p.UsedPct {
		if i == len(ps) {
			ps[i-1] = p // extend the run
		}
		return ps
	}
	return slices.Insert(ps, i, p)
}

// Events returns the usage since the given time, one event per session,
// model and minute.
func (l *Logs) Events(since time.Time) []harness.UsageEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	from := since.Unix() / 60
	var out []harness.UsageEvent
	for _, f := range l.files {
		for _, b := range f.Buckets {
			if b.Minute < from {
				continue
			}
			out = append(out, harness.UsageEvent{Session: f.Session, Parent: f.Parent, Time: time.Unix(b.Minute*60, 0),
				Model: b.Model, Input: b.In, CacheWrite: b.Write, CacheRead: b.Read, Output: b.Out, Cost: b.Cost,
				Context: b.Ctx, ContextWindow: b.Win, Steps: b.Steps, Kind: b.Kind, Repeats: b.Reps,
				ContextTotal: b.CtxT, Large: b.Large})
		}
		if e := f.pending; e != nil && e.Time.Unix()/60 >= from {
			p := *e
			p.Session, p.Parent = f.Session, f.Parent
			p.Steps = max(p.Steps, 1)
			p.ContextTotal, p.Large = p.Context*p.Steps, p.Context > LargeContext
			out = append(out, p)
		}
	}
	return out
}

// Limits returns the latest observation of each limit, with its history.
func (l *Logs) Limits() []harness.Limit {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]harness.Limit, 0, len(l.limits))
	for _, lim := range l.limits {
		cp := *lim
		cp.Points = slices.Clone(lim.Points)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Prune forgets usage and limit history older than Keep, and files that
// are no longer there.
func (l *Logs) Prune(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := now.Add(-Keep)
	for p, f := range l.files {
		if _, err := os.Stat(p); err != nil {
			delete(l.files, p)
			l.dirty = true
			continue
		}
		i := 0
		for i < len(f.Buckets) && f.Buckets[i].Minute < cut.Unix()/60 {
			i++
		}
		if i > 0 {
			f.Buckets = slices.Clone(f.Buckets[i:])
			l.dirty = true
		}
	}
	for _, lim := range l.limits {
		i := 0
		for i < len(lim.Points)-1 && lim.Points[i].Time.Before(cut) {
			i++
		}
		if i > 0 {
			lim.Points = slices.Clone(lim.Points[i:])
			l.dirty = true
		}
	}
}

// Save writes the cache if anything changed.
func (l *Logs) Save() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.dirty {
		return nil
	}
	b, err := json.Marshal(cache{Version: l.version, Files: l.files, Limits: l.limits})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	// A temporary file of its own: ainspect processes running side by
	// side save the same cache.
	tmp, err := os.CreateTemp(filepath.Dir(l.path), filepath.Base(l.path)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), l.path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	l.dirty = false
	return nil
}

// Recent lists the files matching the glob patterns modified since the
// given time.
func Recent(since time.Time, patterns ...string) []string {
	var out []string
	for _, pat := range patterns {
		paths, _ := filepath.Glob(pat)
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.ModTime().After(since) {
				out = append(out, p)
			}
		}
	}
	return out
}

// Source is a set of log files and how to read them.
type Source struct {
	Patterns []string                 // globs naming the files
	Session  func(path string) string // the session a file belongs to
	Parent   func(path string) string // the session that spawned it, if known from the path
	Parse    Parser
	// Pending, if set, reports the step a file's parser still holds open
	// (from its state): the last message of a log is otherwise never
	// complete. It is counted without being committed.
	Pending func(state string) *harness.UsageEvent
}

// Follower keeps a harness's Logs current, reading new lines at most every
// few seconds however often it is asked.
type Follower struct {
	name    string
	version int
	sources []Source

	once sync.Once
	logs *Logs
	mu   sync.Mutex
	last time.Time
}

// NewFollower follows the sources, caching under name; version
// invalidates the cache when a parser changes.
func NewFollower(name string, version int, sources ...Source) *Follower {
	return &Follower{name: name, version: version, sources: sources}
}

func (f *Follower) update(since time.Time) *Logs {
	f.once.Do(func() { f.logs = OpenLogs(f.name, f.version) })
	f.mu.Lock()
	defer f.mu.Unlock()
	if time.Since(f.last) >= 5*time.Second {
		f.last = time.Now()
		for _, s := range f.sources {
			f.logs.Update(Recent(since, s.Patterns...), s)
		}
		f.logs.Prune(time.Now())
		progress(f.name + ": saving the usage cache")
		_ = f.logs.Save()
	}
	return f.logs
}

// Usage returns the usage since the given time.
func (f *Follower) Usage(since time.Time) []harness.UsageEvent { return f.update(since).Events(since) }

// Paths lists what to watch for new usage: the files written to since
// the given time, the directories of the last Keep that files appear in,
// and those directories' parents up to where the patterns' wildcards
// start, where new directories appear (a new project, a new day).
func (f *Follower) Paths(since time.Time) []string {
	var out []string
	recent := time.Now().Add(-Keep)
	for _, s := range f.sources {
		for _, pat := range s.Patterns {
			base := pat
			for strings.ContainsAny(base, "*?[") {
				base = filepath.Dir(base)
			}
			dirs, _ := filepath.Glob(filepath.Dir(pat))
			for _, d := range dirs {
				if fi, err := os.Stat(d); err != nil || !fi.IsDir() || fi.ModTime().Before(recent) {
					continue
				}
				for ; len(d) > len(base); d = filepath.Dir(d) {
					out = append(out, d)
				}
			}
			out = append(out, base)
		}
		out = append(out, Recent(since, s.Patterns...)...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Limits returns the limits the logs reported.
func (f *Follower) Limits() []harness.Limit { return f.update(time.Now().Add(-Keep)).Limits() }
