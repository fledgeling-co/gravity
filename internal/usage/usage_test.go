package usage

import "testing"

// AUTH-15: quota and the failover limit.
func TestQuotaAtLimit(t *testing.T) {
	if (Quota{RemainingFraction: 0.5}).AtLimit() {
		t.Error("half quota is not at limit")
	}
	if !(Quota{RemainingFraction: 0}).AtLimit() {
		t.Error("zero quota is at limit")
	}
}

func TestLowestQuota(t *testing.T) {
	r := NewReport()
	r.Quotas = []Quota{
		{Model: "argon", RemainingFraction: 0.83},
		{Model: "neon", RemainingFraction: 0.55},
		{Model: "carbon", RemainingFraction: 0.92},
	}
	q, ok := r.LowestQuota()
	if !ok || q.Model != "neon" {
		t.Errorf("lowest = %+v, want neon", q)
	}
	if _, ok := NewReport().LowestQuota(); ok {
		t.Error("empty report has no lowest quota")
	}
}

// AUTH-16: honest reporting — a billing link, not a fabricated balance.
func TestReportHonest(t *testing.T) {
	r := NewReport()
	if r.BillingLink != BillingURL {
		t.Errorf("billing link = %q", r.BillingLink)
	}
	// AUTH-16a: free tier without billing cannot run paid tools
	if !r.CanRunPaidTools() {
		t.Error("a billed account can run paid tools")
	}
	r.FreeTierNoBilling = true
	if r.CanRunPaidTools() {
		t.Error("free tier without billing cannot run paid tools")
	}
}
