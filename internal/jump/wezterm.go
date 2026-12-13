package jump

import (
	"encoding/json"
	"fmt"
	"strconv"
)

func weztermPane(listJSON []byte, tty string) (string, error) {
	var panes []struct {
		PaneID  int    `json:"pane_id"`
		TTYName string `json:"tty_name"`
	}
	if err := json.Unmarshal(listJSON, &panes); err != nil {
		return "", fmt.Errorf("wezterm cli list: %w", err)
	}
	for _, p := range panes {
		if p.TTYName == tty {
			return strconv.Itoa(p.PaneID), nil
		}
	}
	return "", fmt.Errorf("no WezTerm pane on %s", tty)
}
