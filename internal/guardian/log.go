package guardian

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// Log is the guardian's append-only JSONL event log. It is the source of
// truth for interventions, so a later ainspect run can still undo what an
// earlier one did.
type Log struct {
	path string
	mu   sync.Mutex
}

const maxLogSize = 8 << 20

// DefaultLogPath is ~/Library/Logs/ainspect/guardian.jsonl on macOS and
// $XDG_STATE_HOME/ainspect/guardian.jsonl elsewhere.
func DefaultLogPath() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Logs", "ainspect", "guardian.jsonl")
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "ainspect", "guardian.jsonl")
}

func OpenLog(path string) *Log { return &Log{path: path} }

func (l *Log) Path() string { return l.path }

// Append writes one event, rotating the file once it grows large.
func (l *Log) Append(e Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	if fi, err := os.Stat(l.path); err == nil && fi.Size() > maxLogSize {
		// Keep interventions that are still active across the rotation.
		_, active, _ := l.replayLocked(0)
		_ = os.Rename(l.path, l.path+".1")
		for _, iv := range active {
			_ = l.writeLocked(Event{Time: iv.Since, Kind: iv.Action, Message: "carried over from rotated log", Intervention: iv})
		}
	}
	return l.writeLocked(e)
}

func (l *Log) writeLocked(e Event) error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// Replay reads the log, returning the last keep events (all if keep <= 0)
// and the interventions not yet restored or ended.
func (l *Log) Replay(keep int) ([]Event, []*Intervention, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.replayLocked(keep)
}

func (l *Log) replayLocked(keep int) ([]Event, []*Intervention, error) {
	f, err := os.Open(l.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	defer f.Close()
	var events []Event
	active := map[string]*Intervention{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		events = append(events, e)
		if keep > 0 && len(events) > 2*keep {
			events = append(events[:0], events[len(events)-keep:]...)
		}
		if e.Intervention == nil {
			continue
		}
		switch e.Kind {
		case EventPause, EventDeprioritize:
			// A pause supersedes an earlier deprioritize of the same target.
			for id, iv := range active {
				if iv.Target == e.Intervention.Target {
					delete(active, id)
				}
			}
			active[e.Intervention.ID] = e.Intervention
			order = append(order, e.Intervention.ID)
		case EventRestore, EventEnded, EventError:
			delete(active, e.Intervention.ID)
		}
	}
	if keep > 0 && len(events) > keep {
		events = events[len(events)-keep:]
	}
	var out []*Intervention
	for _, id := range order {
		if iv, ok := active[id]; ok {
			out = append(out, iv)
			delete(active, id)
		}
	}
	return events, out, sc.Err()
}
