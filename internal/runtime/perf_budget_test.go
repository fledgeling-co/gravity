package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/agents"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/perf"
)

// PERF-4 (PRD §19): active 100-turn session with no subagents stays under
// 150 MiB RSS/heap. Exercises the real Loop, Executor, observation masking,
// and working-view compaction across 100 sequential tool turns.
func TestPERF4_Active100TurnSessionMemory(t *testing.T) {
	const turns = 100
	replies := make([]fakeReply, 0, turns+1)
	for i := 0; i < turns; i++ {
		name := fmt.Sprintf("f%03d.txt", i)
		replies = append(replies, fakeReply{
			calls:  []model.FunctionCall{fc("view_file", map[string]any{"path": name})},
			inTok:  2000 + i*200,
			outTok: 150,
		})
	}
	replies = append(replies, fakeReply{text: "completed 100 turns", inTok: 24000, outTok: 20})

	l, dir, _ := apiLoop(t, replies...)
	l.Budget.MaxTurns = turns + 5
	for i := 0; i < turns; i++ {
		body := strings.Repeat(fmt.Sprintf("turn-%03d line content for compaction test\n", i), 40)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	goruntime.GC()
	var before goruntime.MemStats
	goruntime.ReadMemStats(&before)

	res, err := l.Run(context.Background(), "inspect all 100 files")
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if res.Outcome != outcome.Done {
		t.Fatalf("outcome = %s (%s), want done", res.Outcome, res.Reason)
	}
	if res.Turns != turns+1 {
		t.Fatalf("turns = %d, want %d", res.Turns, turns+1)
	}

	goruntime.GC()
	var after goruntime.MemStats
	goruntime.ReadMemStats(&after)
	liveMiB := float64(after.HeapAlloc) / float64(perf.MiB)
	t.Logf("PERF-4 100-turn active session live heap: %.2f MiB (heap delta: %.2f MiB, budget <=%d MiB)",
		liveMiB, float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/float64(perf.MiB), perf.ActiveMaxRSSMiB)
	if liveMiB > float64(perf.ActiveMaxRSSMiB) {
		t.Fatalf("PERF-4 live heap %.2f MiB exceeded budget %d MiB", liveMiB, perf.ActiveMaxRSSMiB)
	}
}

// PERF-5 (PRD §19, AGENT-1): each additional goroutine subagent adds <= 10 MiB
// memory and spawns 0 extra OS processes.
func TestPERF5_SubagentMemoryAndZeroProcesses(t *testing.T) {
	childCount := func() int {
		out, err := exec.Command("pgrep", "-P", fmt.Sprint(os.Getpid())).Output()
		if err != nil {
			return 0
		}
		n := 0
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(line) != "" {
				n++
			}
		}
		return n
	}

	beforeChildren := childCount()
	goruntime.GC()
	var before goruntime.MemStats
	goruntime.ReadMemStats(&before)

	const nSub = 3
	runner := agents.NewRunner()
	hold := make(chan struct{})
	ready := make(chan struct{}, nSub)
	tasks := make([]agents.Task, nSub)
	for i := 0; i < nSub; i++ {
		idx := i
		tasks[i] = agents.Task{
			Kind:   agents.Explore,
			Limits: agents.Limits{MaxTokens: 4000},
			Run: func(ctx context.Context, allowed []string, lim agents.Limits) (agents.Result, error) {
				l, _, _ := apiLoop(t, fakeReply{text: fmt.Sprintf("subagent-%d ok", idx)})
				allowMap := make(map[string]bool, len(allowed))
				for _, name := range allowed {
					allowMap[name] = true
				}
				l.Exec.AllowedTools = allowMap
				ready <- struct{}{}
				<-hold
				res, err := l.Run(ctx, "read workspace")
				if err != nil {
					return agents.Result{Kind: agents.Explore, Err: err}, err
				}
				return agents.Result{Kind: agents.Explore, Output: res.Text, Tokens: res.Usage.Total()}, nil
			},
		}
	}

	done := make(chan []agents.Result, 1)
	errCh := make(chan error, 1)
	go func() {
		r, err := runner.Spawn(context.Background(), tasks)
		errCh <- err
		done <- r
	}()

	for i := 0; i < nSub; i++ {
		<-ready
	}
	duringChildren := childCount()
	goruntime.GC()
	var during goruntime.MemStats
	goruntime.ReadMemStats(&during)
	close(hold)

	if err := <-errCh; err != nil {
		t.Fatalf("Spawn error: %v", err)
	}
	results := <-done
	for i, r := range results {
		if r.Err != nil {
			t.Fatalf("subagent %d err: %v", i, r.Err)
		}
	}

	deltaPerSubMiB := float64(int64(during.HeapAlloc)-int64(before.HeapAlloc)) / float64(perf.MiB) / nSub
	extraProcs := duringChildren - beforeChildren
	t.Logf("PERF-5 subagents (%d concurrent): delta=%.2f MiB/subagent (budget <=%d MiB), extra OS processes=%d (budget 0)",
		nSub, deltaPerSubMiB, perf.SubagentMaxRSSMiB, extraProcs)
	if extraProcs > 0 {
		t.Fatalf("PERF-5 spawned %d extra OS processes, want 0", extraProcs)
	}
	if deltaPerSubMiB > float64(perf.SubagentMaxRSSMiB) {
		t.Fatalf("PERF-5 heap delta %.2f MiB/subagent exceeded budget %d MiB", deltaPerSubMiB, perf.SubagentMaxRSSMiB)
	}
}
