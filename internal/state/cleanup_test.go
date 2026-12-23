package state

import "testing"

func TestCleanupPolicy(t *testing.T) {
	if got := (CleanupConfig{}).Effective(); got.Mode != "blank" || got.Minutes != 30 {
		t.Fatalf("default config: %+v", got)
	}
	if (CleanupConfig{Mode: "blank", Minutes: 15}).Validate() == nil {
		t.Fatal("only the listed durations are supported")
	}
	if (CleanupConfig{Mode: "all", Minutes: 30}).Validate() == nil {
		t.Fatal("an unknown mode must not be accepted")
	}
}

func TestServiceLeaseAutoCleanupEligible(t *testing.T) {
	if (&Inst{LeaseMode: "service"}).AutoCleanupEligible() || !(&Inst{LeaseMode: "service", IdleCleanup: true}).AutoCleanupEligible() || !(&Inst{}).AutoCleanupEligible() {
		t.Fatal("the service auto-cleanup switch does not tell ordinary instances from task leases")
	}
}
