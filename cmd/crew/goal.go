package main

// A goal's file and its statuses.

// A goal's status.
type GoalStatus string

const (
	GoalDraft     GoalStatus = "draft"
	GoalRunning   GoalStatus = "running"
	GoalDone      GoalStatus = "done"
	GoalAbandoned GoalStatus = "abandoned"
)

var goalStatuses = []GoalStatus{GoalDraft, GoalRunning, GoalDone, GoalAbandoned}

type Goal struct{ Doc }

func (g Goal) Status() GoalStatus { return GoalStatus(g.Get("status")) }
func (g Goal) Project() string    { return g.Get("project") }
func (g Goal) LeadJob() string    { return g.Get("lead_job") }
