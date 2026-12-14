package usage

import (
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"

	"github.com/inferal-oss/ainspect/internal/harness"
)

// LargeContext is the context above which a step counts as large: such a
// step costs about three times one at 100k, since every step re-reads the
// whole context.
const LargeContext = 300_000

var (
	waitNames = []string{"wait", "sleep", "wait_agent", "list_agents", "followup_task", "await",
		"taskoutput", "bashoutput", "monitor", "schedulewakeup"}
	editNames  = []string{"edit", "write", "multiedit", "notebookedit", "apply_patch", "str_replace_editor", "replace", "write_file"}
	readNames  = []string{"read", "grep", "glob", "ls", "view", "read_file", "list_directory", "search_file_content", "read_many_files"}
	agentNames = []string{"spawn_agent", "send_message", "send_message_to_user_async", "agent", "task", "sendmessage",
		"close_agent", "resume_agent", "teamcreate", "taskcreate", "taskupdate", "todowrite"}

	emptyStdin = regexp.MustCompile(`write_stdin\(\s*\{[^}]*chars\s*:\s*(""|''|` + "``" + `)`)
	commandRe  = regexp.MustCompile(`(?:"command"|"cmd"|\bcmd)\s*:\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|` + "`([^`]*)`" + `)`)
	cdPrefix   = regexp.MustCompile(`^(?:cd\s+\S+\s*(?:&&|;)\s*)+`)
	readCmds   = []string{"cat", "grep", "rg", "ls", "head", "tail", "find", "wc", "file", "tree", "stat", "less", "fd"}
	digits     = regexp.MustCompile(`\d+`)
)

// CallKind says what one tool call did, from the tool's name and its
// input (JSON, or the code a harness runs): waiting, editing, reading,
// working with agents, or running something.
func CallKind(name, input string) string {
	n := strings.ToLower(name)
	switch {
	case slices.Contains(waitNames, n), emptyStdin.MatchString(input):
		return harness.StepWait
	case slices.Contains(editNames, n), strings.Contains(input, "apply_patch"):
		return harness.StepEdit
	case slices.Contains(readNames, n):
		return harness.StepRead
	case slices.Contains(agentNames, n):
		return harness.StepAgents
	}
	if cmd := command(input); cmd != "" {
		fields := strings.Fields(cdPrefix.ReplaceAllString(cmd, ""))
		if len(fields) > 0 {
			head := fields[0]
			switch {
			case head == "sleep" && len(cmd) < 200:
				return harness.StepWait
			case slices.Contains(readCmds, head), head == "sed" && slices.Contains(fields, "-n"),
				head == "git" && len(fields) > 1 && slices.Contains([]string{"log", "show", "diff", "status"}, fields[1]):
				return harness.StepRead
			}
		}
	}
	return harness.StepRun
}

// command finds the shell command in a tool call's input, if it has one.
func command(input string) string {
	m := commandRe.FindStringSubmatch(input)
	if m == nil {
		return ""
	}
	for _, g := range m[1:] {
		if g != "" {
			return strings.ReplaceAll(g, `\"`, `"`)
		}
	}
	return ""
}

// StepKind is what a step did, from its calls' kinds: the most
// substantial wins, so a step that edits and waits edited. A step that
// called no tool replied.
func StepKind(kinds []string) string {
	if len(kinds) == 0 {
		return harness.StepReply
	}
	for _, k := range []string{harness.StepEdit, harness.StepRun, harness.StepAgents, harness.StepRead} {
		if slices.Contains(kinds, k) {
			return k
		}
	}
	return harness.StepWait
}

// Signature fingerprints a call, numbers normalised, for spotting repeats.
func Signature(name, input string) string {
	h := fnv.New32a()
	h.Write([]byte(name))
	h.Write([]byte(digits.ReplaceAllString(input, "N")))
	return fmt.Sprintf("%08x", h.Sum32())
}

// RepeatWindow is how many recent calls a repeat is looked for in.
const RepeatWindow = 30

// Repeated reports whether any of the step's call signatures was seen in
// recent, then adds them, keeping the last RepeatWindow.
func Repeated(recent []string, sigs []string) (bool, []string) {
	rep := false
	for _, s := range sigs {
		if slices.Contains(recent, s) {
			rep = true
		}
	}
	recent = append(recent, sigs...)
	if len(recent) > RepeatWindow {
		recent = slices.Clone(recent[len(recent)-RepeatWindow:])
	}
	return rep, recent
}
