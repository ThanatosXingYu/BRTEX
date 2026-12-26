package agent

import (
	"strings"
	"testing"
)

// The planner contract is appended to every planning round (including rounds
// using an operator-customized prompt). Delayed work is limited to one direct
// worker per round and a three-hour horizon so the planner cannot park most of
// its plan far in the future.
func TestPlannerContractScheduledWaitGuidance(t *testing.T) {
	for _, want := range []string{
		"default every new intent to ready now and omit not_before",
		"at most ONE newly added intent may set not_before",
		"no more than 3 hours from the current round",
		"remember the action and trigger with TodoWrite",
		"create the intent in a later round once it is within 3 hours",
		"Do not invent speculative retry times",
		"Every other intent must be ready immediately",
		"future intent must not replace independent work that can run now",
		"reuse an existing matching future intent",
		"Never create a sleep, watch, or polling placeholder intent",
	} {
		if !strings.Contains(planningRoundContract, want) {
			t.Errorf("planningRoundContract missing %q", want)
		}
	}
}

func TestPlannerDefaultScheduledWaitGuidance(t *testing.T) {
	for _, want := range []string{
		"Default to immediately executable work; schedule only a near-term exception",
		"at most ONE newly added intent may set not_before",
		"no more than 3 hours from the current round",
		"remember the action and trigger with TodoWrite",
		"Do not invent speculative recovery retry times",
		"Every other intent must omit not_before and be ready immediately",
	} {
		if !strings.Contains(plannerDefaultTmpl, want) {
			t.Errorf("plannerDefaultTmpl missing %q", want)
		}
	}
}

func TestAddIntentToolScheduledWaitGuidance(t *testing.T) {
	for _, want := range []string{
		"Future-scheduled work",
		"at most ONE newly added intent may set not_before",
		"no more than 3 hours from the current round",
		"remember it with TodoWrite",
		"Every other intent must be ready immediately",
		"Do not invent speculative retry times",
		"Reuse an existing matching future intent",
		"report_planning_wait citing the scheduled intent only when no ready or running work remains",
	} {
		if !strings.Contains(addIntentToolDescription, want) {
			t.Errorf("addIntentToolDescription missing %q", want)
		}
	}
	for _, want := range []string{
		"RFC3339 timestamp with timezone",
		"leave unset for normal work so it can run immediately",
		"At most one newly added intent per planning round may set this field",
		"within the next 3 hours",
		"remember it with TodoWrite",
		"Do not invent speculative retry times",
		"Reuse an existing matching future intent",
		"report_planning_wait citing it (and other real prerequisites) only when no ready or running work remains",
	} {
		if !strings.Contains(addIntentNotBeforeDescription, want) {
			t.Errorf("addIntentNotBeforeDescription missing %q", want)
		}
	}
}
