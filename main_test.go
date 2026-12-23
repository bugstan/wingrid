package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bugstan/wingrid/internal/state"
)

// A reap threshold below the lower limit exits as invalid parameters (code 2); all other errors exit with code 1.
func TestReapUsageExitCode(t *testing.T) {
	_, _, err := state.ReapLimits("1m", "", 0)
	if err == nil || exitCode(usageError{err}) != 2 || exitCode(fmt.Errorf("wrapped: %w", usageError{err})) != 2 {
		t.Errorf("threshold too small: %v", err)
	}
	if exitCode(errors.New("serve is gone")) != 1 {
		t.Error("an ordinary error should give 1")
	}
}
