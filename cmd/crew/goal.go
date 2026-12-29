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

// goalStatusMeans is what crew help says of each.
var goalStatusMeans = map[GoalStatus]string{
	GoalDraft:     "its Goal is being written",
	GoalRunning:   "its goal lead is working",
	GoalDone:      "every task is merged, done or abandoned",
	GoalAbandoned: "stopped; its tasks stay as they are",
}

type Goal struct{ Doc }

func (g Goal) Status() GoalStatus { return GoalStatus(g.Get("status")) }
func (g Goal) Project() string    { return g.Get("project") }
func (g Goal) LeadJob() string    { return g.Get("lead_job") }
