package worker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Data is what a stepped record stores of a step besides its name: its own
// fields as JSON, or nothing for a step that has none. A step a task goes back
// to (Resolving's, Blocked's and Stopped's Then) is stored inside it, by its
// name and its own Data.
func Data(s Step) (json.RawMessage, error) {
	b, err := json.Marshal(s)
	if err != nil || string(b) == "{}" {
		return nil, err
	}
	return b, nil
}

// Load reads a step back from its name and its Data. It refuses a name it
// doesn't know, as from a newer crew, and fields its step doesn't have.
func Load(name string, data json.RawMessage) (Step, error) {
	switch name {
	case Implementing{}.Name():
		return load[Implementing](data)
	case Exhaling{}.Name():
		return load[Exhaling](data)
	case CheckingSize{}.Name():
		return load[CheckingSize](data)
	case ProposingSplit{}.Name():
		return load[ProposingSplit](data)
	case SizeQuestion{}.Name():
		return load[SizeQuestion](data)
	case Observing{}.Name():
		return load[Observing](data)
	case AddressingObserver{}.Name():
		return load[AddressingObserver](data)
	case SecurityReviewing{}.Name():
		return load[SecurityReviewing](data)
	case AddressingSecurity{}.Name():
		return load[AddressingSecurity](data)
	case GatheringEvidence{}.Name():
		return load[GatheringEvidence](data)
	case FixingEvidence{}.Name():
		return load[FixingEvidence](data)
	case OpeningPR{}.Name():
		return load[OpeningPR](data)
	case Reviewing{}.Name():
		return load[Reviewing](data)
	case AddressingReview{}.Name():
		return load[AddressingReview](data)
	case HandingOver{}.Name():
		return load[HandingOver](data)
	case WithUser{}.Name():
		return load[WithUser](data)
	case MergingBase{}.Name():
		return load[MergingBase](data)
	case FixingCI{}.Name():
		return load[FixingCI](data)
	case Answering{}.Name():
		return load[Answering](data)
	case Restacking{}.Name():
		return load[Restacking](data)
	case ResolvingRestack{}.Name():
		return load[ResolvingRestack](data)
	case Retargeting{}.Name():
		return load[Retargeting](data)
	case Resolving{}.Name():
		return load[Resolving](data)
	case Blocked{}.Name():
		return load[Blocked](data)
	case SplitChosen{}.Name():
		return load[SplitChosen](data)
	case Stopped{}.Name():
		return load[Stopped](data)
	case Trying{}.Name():
		return load[Trying](data)
	case Delivered{}.Name():
		return load[Delivered](data)
	case Abandoned{}.Name():
		return load[Abandoned](data)
	}
	return nil, fmt.Errorf("no step is named %q", name)
}

func load[S Step](data json.RawMessage) (Step, error) {
	var s S
	if len(data) == 0 {
		data = json.RawMessage("{}") // so a step that goes back to another refuses to have none
	}
	if err := decode(data, &s); err != nil {
		return nil, fmt.Errorf("step %s: %w", s.Name(), err)
	}
	return s, nil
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
// resumes a call, a BaseChecked for one that resolves a conflict.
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

type resolvingJSON struct {
	Then stored `json:"then"`
}

func (r Resolving) MarshalJSON() ([]byte, error) {
	then, err := store(r.Then)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resolvingJSON{then})
}

func (r *Resolving) UnmarshalJSON(b []byte) (err error) {
	var v resolvingJSON
	if err := decode(b, &v); err != nil {
		return err
	}
	r.Then, err = loadThen[BaseChecked](v.Then)
	return err
}

type blockedJSON struct {
	Question string `json:"question"`
	Then     stored `json:"then"`
}

func (b Blocked) MarshalJSON() ([]byte, error) {
	then, err := store(b.Then)
	if err != nil {
		return nil, err
	}
	return json.Marshal(blockedJSON{b.Question, then})
}

func (b *Blocked) UnmarshalJSON(data []byte) (err error) {
	var v blockedJSON
	if err := decode(data, &v); err != nil {
		return err
	}
	b.Question = v.Question
	b.Then, err = loadThen[Caller](v.Then)
	return err
}

type stoppedJSON struct {
	Then stored `json:"then"`
}

func (s Stopped) MarshalJSON() ([]byte, error) {
	then, err := store(s.Then)
	if err != nil {
		return nil, err
	}
	return json.Marshal(stoppedJSON{then})
}

func (s *Stopped) UnmarshalJSON(b []byte) (err error) {
	var v stoppedJSON
	if err := decode(b, &v); err != nil {
		return err
	}
	s.Then, err = loadThen[Caller](v.Then)
	return err
}
