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
// answered crew's question about it since. It's only for a task with
// no PR on record.
func mayHaveOpened(records []Record) bool {
	mayBeOpen := false
	for _, r := range records {
		if o := r.PROpening(); o != nil {
			mayBeOpen = o.Refused == ""
		}
		if a := r.Answered(); a != nil {
			if q, _ := answerTo(records, a.Question); q != nil && q.Kind == QuestionOpening {
				mayBeOpen = false
			}
		}
	}
	return mayBeOpen
}
