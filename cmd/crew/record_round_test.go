package main

import "testing"

func TestRoundRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"round":{"pr":"7","review_requests":["crew review"]}`:                                     "a round needs its number",
		`"round":{"number":1,"pr":"7"}`:                                                            "a round holds comments, review requests, red CI or a conflict",
		`"round":{"number":1,"pr":"7","red_ci":{"head":"abc1234","checks":[]}}`:                    "a round's red CI needs its head and its checks",
		`"round":{"number":1,"pr":"7","red_ci":{"head":"","checks":["test"]}}`:                     "a round's red CI needs its head and its checks",
		`"round":{"number":1,"pr":"7","conflict":{"base":"main","at":""}}`:                         "a round's conflict needs its base and its commit",
		`"round":{"number":1,"pr":"7","comments":[{"kind":"reply","id":"9","text":"T"}]}`:          `a round's comment is one of ["review" "inline comment" "comment"], not "reply"`,
		`"round":{"number":1,"pr":"7","comments":[{"kind":"comment","id":"","text":"T"}]}`:         "a round's comment needs its id",
		`"round":{"number":1,"pr":"7","comments":[{"kind":"inline comment","id":"9","text":"T"}]}`: "a round's inline comment needs its path",
	})
}
