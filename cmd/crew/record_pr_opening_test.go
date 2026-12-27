package main

import "testing"

// Whether crew may have opened a PR it doesn't know of: it asked, GitHub didn't
// refuse, and nobody has answered crew's question about it since.
func TestWhetherAPRMayHaveOpened(t *testing.T) {
	asked, refused := &PROpening{}, &PROpening{Refused: "GraphQL: no"}
	answers := func(kind QuestionKind) []Payload { return []Payload{&Question{Kind: kind}, &Answered{}} }
	for name, c := range map[string]struct {
		payloads []Payload
		want     bool
	}{
		"nothing asked":                {nil, false},
		"asked":                        {[]Payload{asked}, true},
		"refused":                      {[]Payload{asked, refused}, false},
		"asked again once refused":     {[]Payload{asked, refused, asked}, true},
		"answered":                     {append([]Payload{asked}, answers(QuestionOpening)...), false},
		"another question answered":    {append([]Payload{asked}, answers(QuestionBase)...), true},
		"asked again since the answer": {append(append([]Payload{asked}, answers(QuestionOpening)...), asked), true},
	} {
		t.Run(name, func(t *testing.T) {
			var records []Record
			for _, p := range c.payloads {
				r := newRecord("test", records)
				if a, ok := p.(*Answered); ok {
					a.Question = records[len(records)-1].ID
				}
				r.Payload = p
				records = append(records, r)
			}
			if got := mayHaveOpened(records); got != c.want {
				t.Errorf("a PR may have opened: %v, want %v", got, c.want)
			}
		})
	}
}
