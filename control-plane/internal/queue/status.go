// Package queue holds the job state machine. Status changes go through CanTransition only (SEC-DB-05).
package queue

import "fmt"

// Status is a job status; values mirror contracts/enums.json.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Stale     Status = "stale"
	Failed    Status = "failed"
	Succeeded Status = "succeeded"
	Cancelled Status = "cancelled"
)

// All lists every status, for exhaustive tests.
var All = []Status{Queued, Running, Stale, Failed, Succeeded, Cancelled}

// No dispatched state: under pull, the claim is the dispatch.
var allowed = map[Status]map[Status]struct{}{
	Queued:  {Running: {}, Cancelled: {}},
	Running: {Succeeded: {}, Failed: {}, Cancelled: {}, Stale: {}},
	Stale:   {Queued: {}, Failed: {}},
}

// Parse converts untrusted text to a Status.
func Parse(s string) (Status, error) {
	for _, v := range All {
		if string(v) == s {
			return v, nil
		}
	}
	return "", fmt.Errorf("unknown job status")
}

// CanTransition reports whether from→to is legal. Terminal states never change.
func CanTransition(from, to Status) bool {
	_, ok := allowed[from][to]
	return ok
}

// Terminal reports whether a status is final.
func (s Status) Terminal() bool { return s == Failed || s == Succeeded || s == Cancelled }
