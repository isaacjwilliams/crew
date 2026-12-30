package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

// Data is what a stepped record stores of a step besides its name: its own
// fields as JSON, or nothing for a step that has none. A step a task goes back
// to (the Then of Resolving, JudgingResolution, ShorteningEvidence, Blocked,
// BaseQuestion and Stopped) is stored inside it, by its name and its own Data.
func Data(s Step) (json.RawMessage, error) {
	b, err := json.Marshal(s)
	if err != nil {
		// Give the step's own refusal, not json's wrapping of it, whose
		// wording changes between Go releases.
		if m, ok := errors.AsType[*json.MarshalerError](err); ok {
			err = m.Unwrap()
		}
		return nil, fmt.Errorf("step %s: %w", s.Name(), err)
	}
	if string(b) == "{}" {
		return nil, nil
	}
	return b, nil
}

// EveryStep holds one of each step: Load finds one here by its name. A step
// missing here fails TestEveryStepIsStoredAndLoadsBackAsItself.
var EveryStep = []Step{
	Implementing{}, Exhaling{}, CheckingSize{}, ProposingSplit{}, SizeQuestion{},
	Observing{}, AddressingObserver{}, SecurityReviewing{}, AddressingSecurity{},
	GatheringEvidence{}, FixingEvidence{}, OpeningPR{}, ShorteningEvidence{},
	Reviewing{}, AddressingReview{}, HandingOver{}, WithUser{}, MergingBase{},
	FixingCI{}, Answering{}, Restacking{}, ResolvingRestack{}, JudgingResolution{}, Retargeting{},
	Resolving{}, Blocked{}, BaseQuestion{}, SplitChosen{}, Stopped{}, Trying{}, WithReader{}, Delivered{}, Abandoned{},
}

// Load reads a step back from its name and its Data. It refuses a name it
// doesn't know, as from a newer crew, and fields its step doesn't have.
func Load(name string, data json.RawMessage) (Step, error) {
	i := slices.IndexFunc(EveryStep, func(s Step) bool { return s.Name() == name })
	if i < 0 {
		return nil, fmt.Errorf("no step is named %q", name)
	}
	if len(data) == 0 {
		data = json.RawMessage("{}") // so a step that goes back to another refuses to have none
	}
	s := reflect.New(reflect.TypeOf(EveryStep[i]))
	if err := decode(data, s.Interface()); err != nil {
		return nil, fmt.Errorf("step %s: %w", name, err)
	}
	return s.Elem().Interface().(Step), nil
}

// decode refuses fields v doesn't have, and anything after the one value.
func decode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return errors.New("more than one value")
	}
	return nil
}

// stored is a step inside another: its name, and its own Data.
type stored struct {
	Step string          `json:"step"`
	Data json.RawMessage `json:"data,omitempty"`
}

func store(s Step) (stored, error) {
	if s == nil {
		return stored{}, errors.New("it has no step to go back to")
	}
	data, err := Data(s)
	return stored{s.Name(), data}, err
}

// loadThen loads a stored step, which must be an S: a Caller for a step that
// resumes a call, a BaseChecked for one that settles a conflict or a question
// about the task's base, a WritesBody for one that shortens a PR's evidence.
func loadThen[S Step](st stored) (S, error) {
	var then S
	s, err := Load(st.Step, st.Data)
	if err != nil {
		return then, err
	}
	then, ok := s.(S)
	if !ok {
		return then, fmt.Errorf("it can't go back to %s", st.Step)
	}
	return then, nil
}

// withConflict is how a step that settles a conflict, or judges how one was
// settled, stores it beside the step it goes back to.
type withConflict struct {
	Conflict Conflict `json:"conflict"`
	Then     stored   `json:"then"`
}

func marshalConflict(c Conflict, then Step) ([]byte, error) {
	st, err := store(then)
	if err != nil {
		return nil, err
	}
	return json.Marshal(withConflict{c, st})
}

func unmarshalConflict(b []byte) (c Conflict, then BaseChecked, err error) {
	var v withConflict
	if err := decode(b, &v); err != nil {
		return c, nil, err
	}
	then, err = loadThen[BaseChecked](v.Then)
	return v.Conflict, then, err
}

func (r Resolving) MarshalJSON() ([]byte, error) { return marshalConflict(r.Conflict, r.Then) }

func (r *Resolving) UnmarshalJSON(b []byte) (err error) {
	r.Conflict, r.Then, err = unmarshalConflict(b)
	return err
}

func (j JudgingResolution) MarshalJSON() ([]byte, error) { return marshalConflict(j.Conflict, j.Then) }

func (j *JudgingResolution) UnmarshalJSON(b []byte) (err error) {
	j.Conflict, j.Then, err = unmarshalConflict(b)
	return err
}

// withThen is how a step that keeps only the step it goes back to stores it.
type withThen struct {
	Then stored `json:"then"`
}

func marshalThen(then Step) ([]byte, error) {
	st, err := store(then)
	if err != nil {
		return nil, err
	}
	return json.Marshal(withThen{st})
}

func unmarshalThen[S Step](b []byte) (then S, err error) {
	var v withThen
	if err := decode(b, &v); err != nil {
		return then, err
	}
	return loadThen[S](v.Then)
}

func (s Stopped) MarshalJSON() ([]byte, error) { return marshalThen(s.Then) }

func (s *Stopped) UnmarshalJSON(b []byte) (err error) {
	s.Then, err = unmarshalThen[Caller](b)
	return err
}

func (s ShorteningEvidence) MarshalJSON() ([]byte, error) { return marshalThen(s.Then) }

func (s *ShorteningEvidence) UnmarshalJSON(b []byte) (err error) {
	s.Then, err = unmarshalThen[WritesBody](b)
	return err
}

// withQuestion is how a step that waits on a question stores it, beside the
// step it goes back to.
type withQuestion struct {
	Question string `json:"question"`
	Then     stored `json:"then"`
}

func marshalQuestion(question string, then Step) ([]byte, error) {
	st, err := store(then)
	if err != nil {
		return nil, err
	}
	return json.Marshal(withQuestion{question, st})
}

func unmarshalQuestion[S Step](b []byte) (question string, then S, err error) {
	var v withQuestion
	if err := decode(b, &v); err != nil {
		return "", then, err
	}
	then, err = loadThen[S](v.Then)
	return v.Question, then, err
}

func (b Blocked) MarshalJSON() ([]byte, error) { return marshalQuestion(b.Question, b.Then) }

func (b *Blocked) UnmarshalJSON(data []byte) (err error) {
	b.Question, b.Then, err = unmarshalQuestion[Caller](data)
	return err
}

func (q BaseQuestion) MarshalJSON() ([]byte, error) { return marshalQuestion(q.Question, q.Then) }

func (q *BaseQuestion) UnmarshalJSON(data []byte) (err error) {
	q.Question, q.Then, err = unmarshalQuestion[BaseChecked](data)
	return err
}
