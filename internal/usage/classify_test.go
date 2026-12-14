package usage

import (
	"testing"

	"github.com/inferal-oss/ainspect/internal/harness"
)

func TestCallKind(t *testing.T) {
	for _, c := range []struct{ name, input, want string }{
		{"wait", `{}`, harness.StepWait},
		{"exec", `text(await tools.write_stdin({session_id:3,chars:"",yield_time_ms:30000}))`, harness.StepWait},
		{"exec", `text(await tools.write_stdin({session_id:3,chars:"y\n"}))`, harness.StepRun},
		{"Bash", `{"command":"sleep 60"}`, harness.StepWait},
		{"Bash", `{"command":"cd /src && sed -n '1,80p' main.go"}`, harness.StepRead},
		{"Bash", `{"command":"git diff --stat"}`, harness.StepRead},
		{"Bash", `{"command":"cargo test"}`, harness.StepRun},
		{"exec", `const r=await tools.exec_command({cmd:"rg -n foo src"})`, harness.StepRead},
		{"exec", `text(await tools.apply_patch("*** Begin Patch"))`, harness.StepEdit},
		{"Edit", `{}`, harness.StepEdit},
		{"Read", `{}`, harness.StepRead},
		{"spawn_agent", `{}`, harness.StepAgents},
	} {
		if got := CallKind(c.name, c.input); got != c.want {
			t.Errorf("%s %s = %s, want %s", c.name, c.input, got, c.want)
		}
	}
	if got := StepKind([]string{harness.StepWait, harness.StepEdit}); got != harness.StepEdit {
		t.Errorf("edit and wait = %s", got)
	}
	if got := StepKind(nil); got != harness.StepReply {
		t.Errorf("no calls = %s", got)
	}
	if Signature("Bash", `{"command":"sleep 30"}`) != Signature("Bash", `{"command":"sleep 60"}`) {
		t.Error("numbers should not tell calls apart")
	}
	rep, recent := Repeated(nil, []string{"a"})
	if rep {
		t.Error("first call repeated")
	}
	if rep, _ = Repeated(recent, []string{"a"}); !rep {
		t.Error("second call not repeated")
	}
}
