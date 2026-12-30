package main

// RestackTick, a restack_tick record, is a run of crew tick that passed while a
// push git refused held up the task's restack. Nothing writes one any more, or
// decides from one: ledgers from before the driver may hold them, and crew
// refuses a record of a kind it doesn't know. The type can go once a crew migrate
// step takes those records out.
type RestackTick struct{}

func init() {
	registerPayload("restack_tick", &RestackTick{})
}

func (*RestackTick) check() error { return nil }
