package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// usageURL is where Claude Code's /usage reads the account's limits.
const usageURL = "https://api.anthropic.com/api/oauth/usage"

// keychainEvery is how often the keychain may be read for a renewed
// token: macOS may ask the user on every read.
const keychainEvery = time.Hour

// limitsEvery is how often the limits are fetched; they move slowly.
const limitsEvery = 5 * time.Minute

// limits fetches the account's usage limits with Claude Code's sign-in:
// it reads Claude Code's OAuth token (from the keychain on macOS,
// .credentials.json elsewhere) and calls the endpoint behind Claude Code's
// /usage, which Anthropic doesn't document. It never refreshes the token,
// which would sign Claude Code out; an expired token waits for Claude Code
// to renew it.
type limits struct {
	dir string

	mu      sync.Mutex
	fetched time.Time
	byName  map[string]*harness.Limit
	err     error
	token   oauthToken
	// noKeychain is set once the keychain refused or failed: macOS asks
	// the user on a read, and a denial must not ask again every few
	// minutes. The credentials file is still tried.
	noKeychain bool
	keychainAt time.Time // the last keychain read: at most one an hour
}

type oauthToken struct {
	AccessToken string `json:"accessToken"`
	ExpiresAt   int64  `json:"expiresAt"` // unix milliseconds
}

// Limits reports the account's limits, fetched at most every few minutes.
func (h *Harness) Limits(ctx context.Context) ([]harness.Limit, error) {
	l := h.limits
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.fetched) >= limitsEvery {
		l.fetched = time.Now()
		l.err = l.fetch(ctx)
	}
	out := make([]harness.Limit, 0, len(l.byName))
	for _, lim := range l.byName {
		cp := *lim
		cp.Points = append([]harness.LimitPoint(nil), lim.Points...)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, l.err
}

func (l *limits) fetch(ctx context.Context) error {
	if l.token.AccessToken == "" || time.Now().UnixMilli() >= l.token.ExpiresAt {
		keychain := defaultDir(l.dir) && !l.noKeychain && time.Since(l.keychainAt) >= keychainEvery
		if keychain {
			l.keychainAt = time.Now()
		}
		tok, err := readToken(ctx, l.dir, keychain, &l.noKeychain)
		if err != nil {
			return err
		}
		l.token = tok
	}
	if time.Now().UnixMilli() >= l.token.ExpiresAt {
		return errors.New("Claude Code's sign-in has expired; it renews when Claude Code next runs")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+l.token.AccessToken)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ainspect")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		l.token = oauthToken{} // re-read: Claude Code may have renewed it
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("usage endpoint: %s", resp.Status)
	}
	lims, err := parseLimits(body, time.Now())
	if err != nil {
		return err
	}
	if l.byName == nil {
		l.byName = map[string]*harness.Limit{}
	}
	for _, lim := range lims {
		cur := l.byName[lim.Name]
		if cur != nil {
			lim.Points = append(cur.Points, lim.Points...)
			if n := len(lim.Points); n > 2000 {
				lim.Points = lim.Points[n-2000:]
			}
		}
		l.byName[lim.Name] = &lim
	}
	return nil
}

// parseLimits reads the usage endpoint's answer: an object of limits by
// key ("five_hour", "seven_day", "seven_day_opus", …), each with its
// utilization in percent and when it resets. Unknown keys are kept: a
// window-less or other-app limit is shown, just not split by session.
func parseLimits(body []byte, at time.Time) ([]harness.Limit, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("usage endpoint: %v", err)
	}
	var out []harness.Limit
	for key, v := range raw {
		var w struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		}
		if json.Unmarshal(v, &w) != nil || w.Utilization == nil {
			continue
		}
		lim := harness.Limit{Account: "claude", Points: []harness.LimitPoint{{Time: at, UsedPct: *w.Utilization}}}
		lim.ResetsAt, _ = time.Parse(time.RFC3339, w.ResetsAt)
		rest := ""
		switch {
		case strings.HasPrefix(key, "seven_day"):
			lim.Window, lim.Name, rest = 7*24*time.Hour, "weekly", strings.TrimPrefix(key, "seven_day")
		case strings.HasPrefix(key, "five_hour"):
			lim.Window, lim.Name, rest = 5*time.Hour, "5h", strings.TrimPrefix(key, "five_hour")
		default:
			lim.Name, lim.External = strings.ReplaceAll(key, "_", " "), true
		}
		if rest = strings.TrimPrefix(rest, "_"); rest != "" {
			lim.Name += " " + strings.ReplaceAll(rest, "_", " ")
			switch rest {
			case "opus", "sonnet", "haiku":
				lim.Model = rest
			default:
				lim.External = true // another product's share (other apps, …)
			}
		}
		out = append(out, lim)
	}
	if len(out) == 0 {
		return nil, errors.New("usage endpoint: no limits in the answer")
	}
	return out, nil
}

// readToken reads Claude Code's OAuth token: from the keychain on macOS
// (where macOS may ask whether ainspect may read it), else from
// .credentials.json in Claude's directory. The keychain is read only when
// keychain is set; a read that fails sets *noKeychain, and the keychain is
// not asked again.
func readToken(ctx context.Context, dir string, keychain bool, noKeychain *bool) (oauthToken, error) {
	var tries []func() ([]byte, error)
	if runtime.GOOS == "darwin" && keychain {
		tries = append(tries, func() ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute) // macOS may be asking the user
			defer cancel()
			b, err := exec.CommandContext(ctx, "security", "find-generic-password", "-s", "Claude Code-credentials", "-w").Output()
			if err != nil {
				*noKeychain = true
			}
			return b, err
		})
	}
	tries = append(tries, func() ([]byte, error) { return os.ReadFile(filepath.Join(dir, ".credentials.json")) })
	var errs []error
	switch {
	case runtime.GOOS != "darwin" || keychain:
	case !defaultDir(dir):
		errs = append(errs, errors.New("with CLAUDE_CONFIG_DIR the keychain's sign-in may be another account's, so it is not read"))
	case *noKeychain:
		errs = append(errs, errors.New("the keychain refused it; ainspect asks again when restarted"))
	default:
		errs = append(errs, errors.New("the keychain is read at most once an hour"))
	}
	for _, try := range tries {
		b, err := try()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var c struct {
			OAuth *oauthToken `json:"claudeAiOauth"`
		}
		if json.Unmarshal(b, &c) != nil || c.OAuth == nil || c.OAuth.AccessToken == "" {
			errs = append(errs, errors.New("no Claude sign-in in the credentials"))
			continue
		}
		if time.Now().UnixMilli() >= c.OAuth.ExpiresAt {
			errs = append(errs, errors.New("expired sign-in"))
			continue
		}
		return *c.OAuth, nil
	}
	return oauthToken{}, fmt.Errorf("Claude Code's sign-in: %w", errors.Join(errs...))
}

// defaultDir reports whether dir is Claude Code's default configuration
// directory, whose sign-in the keychain holds. Another one (with
// CLAUDE_CONFIG_DIR) may be another account's, and is not read from the
// keychain.
func defaultDir(dir string) bool {
	home, err := os.UserHomeDir()
	return err == nil && filepath.Clean(dir) == filepath.Join(home, ".claude")
}
