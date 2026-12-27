package main

import "testing"

func TestQuestionRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"question":{"kind":"lead","asker":"crew","for":"user","text":"Q?"}`:                   `a question's kind is one of [worker split parked collaborator nudge red-ci retry-limit hand-over failed-checks open-pieces base edits opening resolution], not "lead"`,
		`"question":{"kind":"worker","asker":"crew","for":"user","text":"Q?"}`:                 `a worker question is asked by worker, not "crew"`,
		`"question":{"kind":"parked","asker":"worker","for":"user","text":"Q?"}`:               `a parked question is asked by lead or goal-lead, not "worker"`,
		`"question":{"kind":"collaborator","asker":"bob","for":"user","text":"Q?"}`:            `a collaborator's question is asked by an @login, not "bob"`,
		`"question":{"kind":"collaborator","asker":"@","for":"user","text":"Q?"}`:              `a collaborator's question is asked by an @login, not "@"`,
		`"question":{"kind":"retry-limit","asker":"worker","for":"user","text":"Q?"}`:          `a retry-limit question is asked by crew, not "worker"`,
		`"question":{"kind":"hand-over","asker":"worker","for":"lead","text":"Q?"}`:            `a hand-over question is asked by crew, not "worker"`,
		`"question":{"kind":"open-pieces","asker":"worker","for":"lead","text":"Q?"}`:          `a open-pieces question is asked by crew, not "worker"`,
		`"question":{"kind":"base","asker":"worker","for":"lead","text":"Q?"}`:                 `a base question is asked by crew, not "worker"`,
		`"question":{"kind":"nudge","asker":"@bob","for":"lead","text":"Q?"}`:                  `a nudge question is asked by crew, not "@bob"`,
		`"question":{"kind":"nudge","asker":"crew","for":"worker","text":"Q?"}`:                `a question is for one of [user lead goal-lead], not "worker"`,
		`"question":{"kind":"nudge","asker":"crew","for":"lead","text":" "}`:                   "a question needs its text",
		`"question":{"kind":"red-ci","asker":"crew","for":"user","text":"Q?"}`:                 "a question names the head it's about if, and only if, it's about red CI",
		`"question":{"kind":"nudge","asker":"crew","for":"lead","text":"Q?","head":"abc1234"}`: "a question names the head it's about if, and only if, it's about red CI",
	})
}
