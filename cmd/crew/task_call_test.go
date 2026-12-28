package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// runsACall puts the task in step with a call running there, and holds its driver's
// lock until the test ends, as the driver that waits on the call does.
func runsACall(t *testing.T, c *Crew, task Task, step worker.Step) Record {
	t.Helper()
	f := testCrew{Crew: c}
	f.moves(t, task, "dispatch", step)
	f.holdDriverLock(t, task)
	return f.startCall(t, task, "s", time.Now())
}

// What a call writes: a turn that starts, one that ends, and a dev server it leaves
// running.
const (
	startsATurn  = `{"type":"system","subtype":"init"}` + "\n"
	endsItsTurn  = `{"type":"result","subtype":"success","num_turns":3,"terminal_reason":"completed","result":"Done."}` + "\n"
	servesTheApp = `{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","run_id":"r1","task_type":"local_bash","description":"Serve the app"}]}` + "\n"
)

// serving is a call whose turn has ended while a dev server it started still runs.
var serving = taskCall{state: callIdle, background: backgroundWork{running: []backgroundPiece{{description: "Serve the app"}}}}

// A task has a call running only while its last call has no end on record, its turn
// goes on, and its driver, on this machine, holds the task's lock.
func TestATasksCall(t *testing.T) {
	step := worker.Implementing{}
	for name, tc := range map[string]struct {
		does func(t *testing.T, f testCrew, task Task)
		want taskCall
	}{
		"no call since the task moved to this machine": {func(t *testing.T, f testCrew, task Task) {
			f.holdDriverLock(t, task)
		}, taskCall{}},
		"a call that has written nothing yet": {func(t *testing.T, f testCrew, task Task) {
			runsACall(t, f.Crew, task, step)
		}, taskCall{state: callAtWork}},
		"a call in its first turn": {func(t *testing.T, f testCrew, task Task) {
			f.writes(t, runsACall(t, f.Crew, task, step).ID+".jsonl", startsATurn+servesTheApp)
		}, taskCall{state: callAtWork}},
		"a call whose turn ended with work in the background": {func(t *testing.T, f testCrew, task Task) {
			f.writes(t, runsACall(t, f.Crew, task, step).ID+".jsonl", startsATurn+servesTheApp+endsItsTurn)
		}, serving},
		"a call whose background work started another turn": {func(t *testing.T, f testCrew, task Task) {
			f.writes(t, runsACall(t, f.Crew, task, step).ID+".jsonl", startsATurn+servesTheApp+endsItsTurn+startsATurn)
		}, taskCall{state: callAtWork}},
		"a call that has ended": {func(t *testing.T, f testCrew, task Task) {
			call := runsACall(t, f.Crew, task, step)
			add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callDied, Why: "it exited"}})
		}, taskCall{}},
		"a task that waits on the user": {func(t *testing.T, f testCrew, task Task) {
			call := runsACall(t, f.Crew, task, step)
			add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callCutShort}})
			f.moves(t, task, "HandedOver", worker.WithUser{})
		}, taskCall{}},
		"a task the user stopped": {func(t *testing.T, f testCrew, task Task) {
			call := runsACall(t, f.Crew, task, step)
			add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callCutShort}})
			f.moves(t, task, moveStop, worker.Stopped{Then: step})
		}, taskCall{}},
		"a call whose driver has gone": {func(t *testing.T, f testCrew, task Task) {
			f.startCall(t, task, "s", time.Now())
		}, taskCall{}},
		"a call on another machine": {func(t *testing.T, f testCrew, task Task) {
			runsACall(t, f.Crew, task, step)
			f.Host = "laptop"
		}, taskCall{state: callUnseen}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			tc.does(t, f, task)
			got := f.openCall(task)
			got.since = time.Time{}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("the task's call is %+v, want %+v", got, tc.want)
			}
		})
	}
}
