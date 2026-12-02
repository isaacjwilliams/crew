package main

// FollowedUp, a followed_up record, says crew sent the task's worker a
// followup: review rounds, a note from the lead, or word that its last turn
// was cut short or ended mid-task. crew followup writes it, under the name of
// the command that sent it, and crew migrate wrote one for each followup a
// task's Log held before then.
type FollowedUp struct{}

func init() { registerPayload("followed_up", &FollowedUp{}) }

func (r Record) FollowedUp() *FollowedUp { p, _ := r.Payload.(*FollowedUp); return p }

func (*FollowedUp) check() error { return nil }

// recordFollowup records that the command by sent the worker a followup.
func (t Task) recordFollowup(by string) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	r := newRecord(by, records)
	r.Payload = &FollowedUp{}
	return t.AddRecords(r)
}
