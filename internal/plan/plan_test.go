package plan

import "testing"

func TestPlanLifecycle(t *testing.T) {
	var p Plan
	if err := p.Add("1", "read the code"); err != nil {
		t.Fatal(err)
	}
	if err := p.Add("2", "make the edit"); err != nil {
		t.Fatal(err)
	}
	if err := p.Add("1", "dup"); err == nil {
		t.Error("duplicate id should be rejected")
	}
	if p.Count(Pending) != 2 {
		t.Errorf("pending = %d, want 2", p.Count(Pending))
	}
	if err := p.SetStatus("1", InProgress); err != nil {
		t.Fatal(err)
	}
	if it, _ := p.Get("1"); it.Status != InProgress {
		t.Error("status not set")
	}
	if err := p.SetStatus("1", Status("weird")); err == nil {
		t.Error("invalid status should be rejected")
	}
	if err := p.SetStatus("nope", Done); err == nil {
		t.Error("unknown id should be rejected")
	}
}

func TestPlanCompletion(t *testing.T) {
	var p Plan
	p.Add("1", "a")
	p.Add("2", "b")
	if p.Complete() {
		t.Error("not complete with pending items")
	}
	if len(p.OpenItems()) != 2 {
		t.Errorf("open = %d, want 2", len(p.OpenItems()))
	}
	p.SetStatus("1", Done)
	p.SetStatus("2", Done)
	if !p.Complete() {
		t.Error("should be complete")
	}
	if len(p.OpenItems()) != 0 {
		t.Error("no open items when complete")
	}
}

func TestPlanConcurrentSnapshotAndReplace(t *testing.T) {
	var p Plan
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			p.Replace([]Item{
				{ID: "1", Text: "step one", Status: InProgress},
				{ID: "2", Text: "step two", Status: Pending},
			})
			_ = p.SetStatus("1", Done)
		}
	}()
	for i := 0; i < 100; i++ {
		_ = p.Snapshot()
		_ = p.OpenItems()
		_ = p.Count(Done)
		_ = p.Complete()
	}
	<-done
}
