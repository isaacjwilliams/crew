package worker

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// onFile is why a stored name can't just follow a rename or a removal in Go.
const onFile = "records on file hold the old name and may still be decided from"

// pinnedMoves is the name each move is stored under in a stepped record, by
// where the move is declared: "Type.Move", or "Move" for a function. A new move
// adds its name. When a move is renamed in Go, change its key and keep its name:
// records are never rewritten.
var pinnedMoves = map[string]string{
	"dispatch":            "dispatch", // crew dispatch's move, which no step or function makes
	"migrate":             "migrate",  // crew migrate's move, the same
	"ongoing.Abandon":     "Abandon",
	"withPR.Merged":       "Merged",
	"raisable.RiskRaised": "RiskRaised",
	"Asked":               "Asked",
	"Conflicted":          "Conflicted",
	"AskedBase":           "AskedBase",
	"Stop":                "Stop",

	"Implementing.Implemented":             "Implemented",
	"Exhaling.Exhaled":                     "Exhaled",
	"Exhaling.Skipped":                     "Skipped",
	"CheckingSize.Under":                   "Under",
	"CheckingSize.Over":                    "Over",
	"CheckingSize.Skipped":                 "Skipped",
	"ProposingSplit.Proposed":              "Proposed",
	"SizeQuestion.Split":                   "Split",
	"SizeQuestion.ReviewAnyway":            "ReviewAnyway",
	"Observing.Found":                      "Found",
	"Observing.Nothing":                    "Nothing",
	"Observing.Skipped":                    "Skipped",
	"AddressingObserver.Addressed":         "Addressed",
	"SecurityReviewing.Found":              "Found",
	"SecurityReviewing.Nothing":            "Nothing",
	"SecurityReviewing.Skipped":            "Skipped",
	"SecurityReviewing.Committed":          "Committed",
	"AddressingSecurity.Addressed":         "Addressed",
	"AddressingSecurity.AllDeclined":       "AllDeclined",
	"GatheringEvidence.AllHeld":            "AllHeld",
	"GatheringEvidence.AllHeldForReview":   "AllHeldForReview",
	"GatheringEvidence.AllHeldNoPR":        "AllHeldNoPR",
	"GatheringEvidence.SomeFailed":         "SomeFailed",
	"GatheringEvidence.Committed":          "Committed",
	"GatheringEvidence.SecurityOwed":       "SecurityOwed",
	"FixingEvidence.Fixed":                 "Fixed",
	"FixingEvidence.FixedOutsideCode":      "FixedOutsideCode",
	"OpeningPR.Opened":                     "Opened",
	"OpeningPR.NoReview":                   "NoReview",
	"OpeningPR.TextRecorded":               "TextRecorded",
	"OpeningPR.SecurityOwed":               "SecurityOwed",
	"OpeningPR.WorkChanged":                "WorkChanged",
	"OpeningPR.EvidenceTooLong":            "EvidenceTooLong",
	"ShorteningEvidence.Shortened":         "Shortened",
	"ShorteningEvidence.Fits":              "Fits",
	"Reviewing.Found":                      "Found",
	"Reviewing.Clean":                      "Clean",
	"Reviewing.Incomplete":                 "Incomplete",
	"AddressingReview.Clean":               "Clean",
	"AddressingReview.ReviewAgain":         "ReviewAgain",
	"AddressingReview.OutOfBudget":         "OutOfBudget",
	"AddressingReview.Incomplete":          "Incomplete",
	"HandingOver.HandedOver":               "HandedOver",
	"HandingOver.RefusedNoPR":              "RefusedNoPR",
	"HandingOver.RefusedNoText":            "RefusedNoText",
	"HandingOver.RefusedEvidence":          "RefusedEvidence",
	"HandingOver.RefusedNoReview":          "RefusedNoReview",
	"HandingOver.RefusedSecurity":          "RefusedSecurity",
	"HandingOver.RefusedCriteria":          "RefusedCriteria",
	"HandingOver.EvidenceTooLong":          "EvidenceTooLong",
	"WithUser.Conflict":                    "Conflict",
	"WithUser.CIRed":                       "CIRed",
	"WithUser.Comments":                    "Comments",
	"WithUser.ReviewAsked":                 "ReviewAsked",
	"WithUser.ParentMoved":                 "ParentMoved",
	"WithUser.BaseChanged":                 "BaseChanged",
	"MergingBase.Clean":                    "Clean",
	"MergingBase.Conflicted":               "Conflicted",
	"FixingCI.Explained":                   "Explained",
	"Answering.Answered":                   "Answered",
	"Answering.SplitChosen":                "SplitChosen",
	"Restacking.Clean":                     "Clean",
	"Restacking.Conflicted":                "Conflicted",
	"Retargeting.Retargeted":               "Retargeted",
	"Resolving.Resolved":                   "Resolved",
	"Resolving.ResolvedAfterReview":        "ResolvedAfterReview",
	"ResolvingRestack.Resolved":            "Resolved",
	"ResolvingRestack.ResolvedAfterReview": "ResolvedAfterReview",
	"JudgingResolution.NoReview":           "NoReview",
	"JudgingResolution.NeedsReview":        "NeedsReview",
	"Blocked.Answered":                     "Answered",
	"BaseQuestion.Answered":                "Answered",
	"Stopped.Released":                     "Released",
	"Trying.Concluded":                     "Concluded",
	"WithReader.Dismissed":                 "Dismissed",
}

// A move that's renamed or removed in Go is found here, whoever makes it.
func TestEveryMoveHasAPinnedName(t *testing.T) {
	declared := declaredMoves(checkedPackage(t))
	declared["dispatch"], declared["migrate"] = true, true
	for _, key := range slices.Sorted(maps.Keys(pinnedMoves)) {
		if !declared[key] {
			t.Errorf("%s is gone, and it was stored as %q: %s. If it was renamed, change its key in pinnedMoves and keep its name. "+
				"If it was removed, first check that nothing crew decides needs %[2]q, then take it out of pinnedMoves and moveNames.", key, pinnedMoves[key], onFile)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(declared)) {
		if pinnedMoves[key] == "" {
			t.Errorf("%s has no name in pinnedMoves. If it's new, add one there and in moveNames. If it's an old move renamed, keep the name that one had: %s.", key, onFile)
		}
	}
}

// The names crew takes for each step's moves are the pinned ones, no more and
// no fewer.
func TestMoveNamesAreThePinnedOnes(t *testing.T) {
	stepNames := map[string]string{} // by type
	for _, s := range EveryStep {
		stepNames[reflect.TypeOf(s).Name()] = s.Name()
	}
	pinned := map[string][]string{} // by the step's stored name, or "" for the shared ones
	for key, name := range pinnedMoves {
		from, _, _ := strings.Cut(key, ".")
		pinned[stepNames[from]] = append(pinned[stepNames[from]], name)
	}
	taken := maps.Clone(moveNames)
	taken[""] = sharedMoveNames
	for step := range pinned {
		if _, ok := taken[step]; !ok {
			taken[step] = nil
		}
	}
	for step, names := range taken {
		if got, want := slices.Sorted(slices.Values(names)), slices.Sorted(slices.Values(pinned[step])); !slices.Equal(got, want) {
			t.Errorf("the moves out of step %q are stored as %q, and pinned as %q: %s. Keep each pinned name, whatever its move is called in Go.", step, got, want, onFile)
		}
	}
}

// Any step's move has a name CheckMove takes, and so has a shared one.
func TestCheckMove(t *testing.T) {
	for name, want := range map[string]string{
		"ReviewAnyway": "",
		"dispatch":     "",
		"Raised":       `no move is named "Raised"`,
	} {
		got := ""
		if err := CheckMove(name); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("CheckMove(%q) = %q, want %q", name, got, want)
		}
	}
}

// A name another step's move has is no name for this one's.
func TestCheckMoveFrom(t *testing.T) {
	for _, c := range []struct {
		step       Step
		name, want string
	}{
		{Observing{}, "Found", ""},
		{Observing{}, "Asked", ""},
		{Blocked{}, "Replied", `step blocked has no move named "Replied"`},
		{Observing{}, "Clean", `step observing has no move named "Clean"`},
	} {
		got := ""
		if err := CheckMoveFrom(c.step, c.name); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("CheckMoveFrom(%s, %q) = %q, want %q", c.step.Name(), c.name, got, c.want)
		}
	}
}
