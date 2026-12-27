package main

// PROpening, a pr_opening record, is crew's one request that GitHub open the
// task's PR. crew's driver writes it just before it asks, so a request that was
// never sent, or whose answer was lost, may have opened a PR. When GitHub refuses
// it, the driver writes another, with Refused.
type PROpening struct {
	Refused string `json:"refused,omitempty"` // what GitHub said, when it opened nothing
}

func init() { registerPayload("pr_opening", &PROpening{}) }

func (r Record) PROpening() *PROpening { p, _ := r.Payload.(*PROpening); return p }

func (*PROpening) check() error { return nil }

// mayHaveOpened says whether crew asked GitHub to open the task's PR, and the
// records don't say what came of it: GitHub didn't refuse, and nobody has
// answered crew's question about it since. A PR on the task's record says it all,
// so ask only while there's none.
func mayHaveOpened(records []Record) bool {
	unknown := false
	for _, r := range records {
		if o := r.PROpening(); o != nil {
			unknown = o.Refused == ""
		}
		if a := r.Answered(); a != nil {
			if q, _ := answerTo(records, a.Question); q != nil && q.Kind == QuestionOpening {
				unknown = false
			}
		}
	}
	return unknown
}

// beforeOpeningQuestions is the entry that put the task at the step it entered at
// the record at, before crew asked anything about opening the PR there. The step's
// call returned since that entry, and the PR opens from what it returned however
// many questions came in between.
func beforeOpeningQuestions(records []Record, at Record) Record {
	for at.Stepped() != nil && at.Stepped().Move == moveAnswered {
		asked, _ := stepBefore(records, at)
		if asked.Stepped() == nil {
			break
		}
		if q, waits := questionOf(records, asked); !waits || q.Question().Kind != QuestionOpening {
			break
		}
		at, _ = stepBefore(records, asked)
	}
	return at
}
