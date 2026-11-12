package queue

import "testing"

func TestTransitions_ExhaustiveTable(t *testing.T) {
	legal := map[[2]Status]bool{
		{Queued, Running}: true, {Queued, Cancelled}: true,
		{Running, Succeeded}: true, {Running, Failed}: true, {Running, Cancelled}: true, {Running, Stale}: true,
		{Stale, Queued}: true, {Stale, Failed}: true,
	}
	for _, from := range All {
		for _, to := range All {
			if got := CanTransition(from, to); got != legal[[2]Status{from, to}] {
				t.Errorf("%s→%s: got %v", from, to, got)
			}
		}
	}
}

func TestTerminalStatesNeverChange(t *testing.T) {
	for _, s := range All {
		if !s.Terminal() {
			continue
		}
		for _, to := range All {
			if CanTransition(s, to) {
				t.Errorf("terminal %s must not move to %s", s, to)
			}
		}
	}
}

func TestParse_RejectsUnknown(t *testing.T) {
	for _, in := range []string{"", "dispatched", "QUEUED", "queued "} {
		if _, err := Parse(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}
