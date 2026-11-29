package shell

import (
	"context"
	"strings"
	"testing"
)

func TestJobBasicAndExit(t *testing.T) {
	jm := NewJobManager(New())
	id, err := jm.Start("echo hello", Options{}, ReadySpec{})
	if err != nil {
		t.Fatal(err)
	}
	// Status returns on new output or exit, so drain until the job has exited.
	var out strings.Builder
	var st JobStatus
	for i := 0; i < 50; i++ {
		st, _ = jm.Status(context.Background(), id, 1)
		out.WriteString(st.Output)
		if !st.Running {
			break
		}
	}
	if !strings.Contains(out.String(), "hello") {
		t.Errorf("output = %q, want hello", out.String())
	}
	if st.Running || st.ExitCode != 0 {
		t.Errorf("job should have exited 0: %+v", st)
	}
}

func TestJobExitCode(t *testing.T) {
	jm := NewJobManager(New())
	id, _ := jm.Start("exit 2", Options{}, ReadySpec{})
	st, _ := jm.Status(context.Background(), id, 2)
	if st.ExitCode != 2 {
		t.Errorf("exit code = %d, want 2", st.ExitCode)
	}
}

// SHELL-4: readiness by a regex on output.
func TestJobReadyRegex(t *testing.T) {
	jm := NewJobManager(New())
	id, _ := jm.Start("echo listening-on-4000; sleep 0.3", Options{}, ReadySpec{Regex: "listening-on"})
	st, _ := jm.Status(context.Background(), id, 2)
	if !st.Ready {
		t.Errorf("job should be ready after the regex matched: %+v", st)
	}
}

// SHELL-2/3: incremental output and listing.
func TestJobIncrementalAndList(t *testing.T) {
	jm := NewJobManager(New())
	id, _ := jm.Start("printf 'a\\n'; sleep 0.2; printf 'b\\n'", Options{}, ReadySpec{})
	// first read gets 'a' (waits for the first output)
	st, _ := jm.Status(context.Background(), id, 1)
	if !strings.Contains(st.Output, "a") {
		t.Errorf("first status missing a: %q", st.Output)
	}
	// subsequent read gets 'b' after it arrives
	st, _ = jm.Status(context.Background(), id, 1)
	if !strings.Contains(st.Output, "b") {
		t.Errorf("second status missing b: %q", st.Output)
	}
	if len(jm.List()) != 1 {
		t.Errorf("job list = %d, want 1", len(jm.List()))
	}
}

func TestStatusUnknownJob(t *testing.T) {
	jm := NewJobManager(New())
	if _, err := jm.Status(context.Background(), "nope", 0); err == nil {
		t.Error("unknown job should error")
	}
}
