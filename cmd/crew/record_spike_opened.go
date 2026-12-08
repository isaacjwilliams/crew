package main

import "errors"

// SpikeOpened, a spike_opened record, ties a spike to the item still to learn
// that it was opened to answer. crew new writes it in the records of the draft
// the spike informs, beside the item, when it opens the spike. The item stays
// open until crew learned settles it.
type SpikeOpened struct {
	Item  string `json:"item"`  // the ToLearn record's ID
	Spike string `json:"spike"` // the spike's task ID
}

func init() { registerPayload("spike_opened", &SpikeOpened{}) }

func (r Record) SpikeOpened() *SpikeOpened { p, _ := r.Payload.(*SpikeOpened); return p }

func (s *SpikeOpened) check() error {
	if s.Item == "" || s.Spike == "" {
		return errors.New("a spike_opened record needs its item and its spike")
	}
	return nil
}

func (s *SpikeOpened) names() link { return link{s.Item, kindToLearn, "opens a spike for"} }
func (*SpikeOpened) settles() bool { return false }
func (s *SpikeOpened) lines(r Record) []string {
	return []string{"spike " + s.Spike + " opened to answer it " + stamp(r)}
}

// answeredBy is the item a spike was opened to answer, among a draft's items,
// and false when it answers none of them.
func answeredBy(items []Item, spike Task) (Item, bool) {
	for _, i := range items {
		for _, r := range i.FollowUps {
			if s := r.SpikeOpened(); s != nil && s.Spike == spike.ID() {
				return i, true
			}
		}
	}
	return Item{}, false
}
