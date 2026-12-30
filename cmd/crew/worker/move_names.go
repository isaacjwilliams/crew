package worker

import (
	"fmt"
	"slices"
)

// moveNames are the names a stepped record stores for the moves out of each
// step, by the step's own stored name. crew decides from these names in records
// already on file, so a move renamed in Go keeps its name here: pinnedMoves
// (move_names_test.go) holds each one.
var moveNames = map[string][]string{
	"implementing":        {"Implemented"},
	"exhaling":            {"Exhaled", "Skipped"},
	"checking-size":       {"Under", "Over", "Skipped"},
	"proposing-split":     {"Proposed"},
	"size-question":       {"Split", "ReviewAnyway"},
	"observing":           {"Found", "Nothing", "Skipped"},
	"addressing-observer": {"Addressed"},
	"security-reviewing":  {"Found", "Nothing", "Skipped", "Committed"},
	"addressing-security": {"Addressed", "AllDeclined"},
	"gathering-evidence":  {"AllHeld", "AllHeldForReview", "AllHeldNoPR", "SomeFailed", "Committed", "SecurityOwed"},
	"fixing-evidence":     {"Fixed", "FixedOutsideCode"},
	"opening-pr":          {"Opened", "NoReview", "TextRecorded", "SecurityOwed", "WorkChanged", "EvidenceTooLong"},
	"shortening-evidence": {"Shortened", "Fits"},
	"reviewing":           {"Found", "Clean", "Incomplete"},
	"addressing-review":   {"Clean", "ReviewAgain", "OutOfBudget", "Incomplete"},
	"handing-over":        {"HandedOver", "RefusedNoPR", "RefusedNoText", "RefusedEvidence", "RefusedNoReview", "RefusedSecurity", "RefusedCriteria", "EvidenceTooLong"},
	"with-user":           {"Conflict", "CIRed", "Comments", "ReviewAsked", "ParentMoved", "BaseChanged"},
	"merging-base":        {"Clean", "Conflicted"},
	"fixing-ci":           {"Explained"},
	"answering":           {"Answered", "SplitChosen"},
	"restacking":          {"Clean", "Conflicted"},
	"retargeting":         {"Retargeted"},
	"resolving":           {"Resolved", "ResolvedAfterReview"},
	"resolving-restack":   {"Resolved", "ResolvedAfterReview"},
	"judging-resolution":  {"NoReview", "NeedsReview"},
	"blocked":             {"Answered"},
	"base-question":       {"Answered"},
	"stopped":             {"Released"},
	"trying":              {"Concluded"},
	"with-reader":         {"Dismissed"},
}

// sharedMoveNames are the names of the moves that leave no one step: dispatch
// and migrate, which enter the machine, and those many steps share.
var sharedMoveNames = []string{"dispatch", "migrate", "Abandon", "Merged", "RiskRaised", "Asked", "Conflicted", "AskedBase", "Stop"}

// CheckMove refuses a name that no move of the machine is stored under.
func CheckMove(name string) error {
	if slices.Contains(sharedMoveNames, name) {
		return nil
	}
	for _, names := range moveNames {
		if slices.Contains(names, name) {
			return nil
		}
	}
	return fmt.Errorf("no move is named %q", name)
}

// CheckMoveFrom refuses a name that no move out of step is stored under, even
// one that another step's move has. Any step takes every shared name.
func CheckMoveFrom(step Step, name string) error {
	if slices.Contains(sharedMoveNames, name) || slices.Contains(moveNames[step.Name()], name) {
		return nil
	}
	return fmt.Errorf("step %s has no move named %q", step.Name(), name)
}
