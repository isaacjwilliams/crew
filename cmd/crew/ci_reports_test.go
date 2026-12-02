package main

import "testing"

// Red CI on a head is reported when a review round's line names it, or when
// crew ci-fix put it to the user in a red CI question. A line typed under Open
// questions in its wording, as on ccc3333, reports nothing.
func TestCIReported(t *testing.T) {
	task := learnTask(t, reportsTask)
	add(t, task, Record{Payload: &Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "ddd4444", Text: "CI is still red on ddd4444."}})
	for head, want := range map[string]bool{"aaa1111": true, "bbb2222": true, "ddd4444": true, "0000000": false, "9999999": false, "ccc3333": false, "eee5555": false} {
		if got, err := task.CIReported(head); got != want || err != nil {
			t.Errorf("CIReported(%s) = %v, %v; want %v", head, got, err, want)
		}
	}
}
