package worker

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// A move's row: the step it leaves, the move, and the step it enters. got is
// the move made on from.
type move struct {
	from Step
	move string
	got  Step
	want Step
}

// conflict is what the moves to Resolving are given to settle.
var conflict = Conflict{Was: "abc123", Onto: "def456", Leaves: []string{"789abc"}}

// moves is a row for every move in the machine. TestEveryMoveHasARow holds it
// to the package's methods.
var moves = []move{
	// A move every step embeds is made from one of them.
	{Implementing{}, "Abandon", Implementing{}.Abandon(), Abandoned{}},
	{WithUser{}, "Merged", WithUser{}.Merged(), Delivered{}},
	{OpeningPR{}, "RiskRaised", OpeningPR{}.RiskRaised(), Exhaling{}},

	{Implementing{}, "Implemented", Implementing{}.Implemented(Implemented{}), Exhaling{}},
	{Exhaling{}, "Exhaled", Exhaling{}.Exhaled(Exhaled{}), CheckingSize{}},
	{Exhaling{}, "Skipped", Exhaling{}.Skipped(), CheckingSize{}},
	{CheckingSize{}, "Under", CheckingSize{}.Under(), Observing{}},
	{CheckingSize{}, "Over", CheckingSize{}.Over(), ProposingSplit{}},
	{CheckingSize{}, "Skipped", CheckingSize{}.Skipped(), Observing{}},
	{ProposingSplit{}, "Proposed", ProposingSplit{}.Proposed(SplitPlan{}, "q1"), SizeQuestion{Question: "q1"}},
	{SizeQuestion{}, "Split", SizeQuestion{}.Split(), SplitChosen{}},
	{SizeQuestion{}, "ReviewAnyway", SizeQuestion{}.ReviewAnyway(), Observing{}},
	{Observing{}, "Found", Observing{}.Found(Observed{}), AddressingObserver{}},
	{Observing{}, "Nothing", Observing{}.Nothing(Observed{}), SecurityReviewing{}},
	{Observing{}, "Skipped", Observing{}.Skipped(), SecurityReviewing{}},
	{AddressingObserver{}, "Addressed", AddressingObserver{}.Addressed(Addressed{}), SecurityReviewing{}},
	{SecurityReviewing{}, "Found", SecurityReviewing{}.Found(SecurityReviewed{}), AddressingSecurity{}},
	{SecurityReviewing{}, "Nothing", SecurityReviewing{}.Nothing(SecurityReviewed{}), GatheringEvidence{}},
	{SecurityReviewing{}, "Skipped", SecurityReviewing{}.Skipped(), GatheringEvidence{}},
	{SecurityReviewing{}, "Committed", SecurityReviewing{}.Committed(), SecurityReviewing{ReviewOwed: true}},
	// A review owed before the security review is owed after it, whatever that finds.
	{SecurityReviewing{ReviewOwed: true}, "Found", SecurityReviewing{ReviewOwed: true}.Found(SecurityReviewed{}), AddressingSecurity{ReviewOwed: true}},
	{SecurityReviewing{ReviewOwed: true}, "Nothing", SecurityReviewing{ReviewOwed: true}.Nothing(SecurityReviewed{}), GatheringEvidence{ReviewOwed: true}},
	{SecurityReviewing{ReviewOwed: true}, "Skipped", SecurityReviewing{ReviewOwed: true}.Skipped(), GatheringEvidence{ReviewOwed: true}},
	{AddressingSecurity{ReviewOwed: true}, "AllDeclined", AddressingSecurity{ReviewOwed: true}.AllDeclined(SecurityAddressed{}), GatheringEvidence{ReviewOwed: true}},
	{AddressingSecurity{}, "Addressed", AddressingSecurity{}.Addressed(SecurityAddressed{}), GatheringEvidence{ReviewOwed: true}},
	{AddressingSecurity{}, "AllDeclined", AddressingSecurity{}.AllDeclined(SecurityAddressed{}), GatheringEvidence{}},
	{GatheringEvidence{}, "AllHeld", GatheringEvidence{}.AllHeld(Gathered{}), OpeningPR{}},
	{GatheringEvidence{ReviewOwed: true}, "AllHeldForReview", GatheringEvidence{ReviewOwed: true}.AllHeldForReview(Gathered{}, 3), Reviewing{Review: 3}},
	{GatheringEvidence{}, "AllHeldNoPR", GatheringEvidence{}.AllHeldNoPR(Gathered{}), HandingOver{}},
	{GatheringEvidence{}, "SomeFailed", GatheringEvidence{}.SomeFailed(Gathered{}), FixingEvidence{}},
	{GatheringEvidence{ReviewOwed: true}, "SomeFailed", GatheringEvidence{ReviewOwed: true}.SomeFailed(Gathered{}), FixingEvidence{ReviewOwed: true}},
	{GatheringEvidence{}, "Committed", GatheringEvidence{}.Committed(), GatheringEvidence{ReviewOwed: true}},
	{GatheringEvidence{ReviewOwed: true}, "SecurityOwed", GatheringEvidence{ReviewOwed: true}.SecurityOwed(), SecurityReviewing{ReviewOwed: true}},
	{FixingEvidence{}, "Fixed", FixingEvidence{}.Fixed(Fixed{}), GatheringEvidence{ReviewOwed: true}},
	{FixingEvidence{}, "FixedOutsideCode", FixingEvidence{}.FixedOutsideCode(Fixed{}), GatheringEvidence{}},
	{FixingEvidence{ReviewOwed: true}, "FixedOutsideCode", FixingEvidence{ReviewOwed: true}.FixedOutsideCode(Fixed{}), GatheringEvidence{ReviewOwed: true}},
	{OpeningPR{}, "Opened", OpeningPR{}.Opened(PRText{}), Reviewing{Review: 1}},
	{OpeningPR{}, "SecurityOwed", OpeningPR{}.SecurityOwed(), SecurityReviewing{}},
	{OpeningPR{}, "WorkChanged", OpeningPR{}.WorkChanged(), GatheringEvidence{ReviewOwed: true}},
	{OpeningPR{}, "NoReview", OpeningPR{}.NoReview(PRText{}), HandingOver{}},
	{OpeningPR{TextOnly: true}, "TextRecorded", OpeningPR{TextOnly: true}.TextRecorded(PRText{}), HandingOver{}},
	{OpeningPR{TextOnly: true}, "EvidenceTooLong", OpeningPR{TextOnly: true}.EvidenceTooLong(), ShorteningEvidence{Then: OpeningPR{TextOnly: true}}},
	{ShorteningEvidence{Then: OpeningPR{TextOnly: true}}, "Shortened", ShorteningEvidence{Then: OpeningPR{TextOnly: true}}.Shortened(EvidenceShortened{}), OpeningPR{TextOnly: true}},
	{ShorteningEvidence{Then: HandingOver{}}, "Fits", ShorteningEvidence{Then: HandingOver{}}.Fits(), HandingOver{}},
	{Reviewing{Review: 2}, "Found", Reviewing{Review: 2}.Found(Reviewed{}), AddressingReview{Review: 2}},
	{Reviewing{Review: 2}, "Clean", Reviewing{Review: 2}.Clean(Reviewed{}), HandingOver{}},
	{Reviewing{Review: 2}, "Incomplete", Reviewing{Review: 2}.Incomplete(Reviewed{}), HandingOver{}},
	{AddressingReview{Review: 2}, "Clean", AddressingReview{Review: 2}.Clean(ReviewAddressed{}), HandingOver{}},
	{AddressingReview{Review: 2}, "ReviewAgain", AddressingReview{Review: 2}.ReviewAgain(ReviewAddressed{}), Reviewing{Review: 3}},
	{AddressingReview{Review: 2}, "OutOfBudget", AddressingReview{Review: 2}.OutOfBudget(ReviewAddressed{}), HandingOver{}},
	{AddressingReview{Review: 2}, "Incomplete", AddressingReview{Review: 2}.Incomplete(ReviewAddressed{}), HandingOver{}},
	{HandingOver{}, "HandedOver", HandingOver{}.HandedOver(), WithUser{}},
	{HandingOver{}, "RefusedNoPR", HandingOver{}.RefusedNoPR("no PR"), OpeningPR{}},
	{HandingOver{}, "RefusedNoText", HandingOver{}.RefusedNoText("no body"), OpeningPR{TextOnly: true}},
	{HandingOver{}, "RefusedEvidence", HandingOver{}.RefusedEvidence("stale"), GatheringEvidence{}},
	{HandingOver{}, "RefusedNoReview", HandingOver{}.RefusedNoReview("none"), Reviewing{Review: 1}},
	{HandingOver{}, "RefusedSecurity", HandingOver{}.RefusedSecurity("high"), SecurityReviewing{}},
	{HandingOver{}, "RefusedCriteria", HandingOver{}.RefusedCriteria("no items"), GatheringEvidence{}},
	{HandingOver{}, "EvidenceTooLong", HandingOver{}.EvidenceTooLong("too long"), ShorteningEvidence{Then: HandingOver{}}},
	{WithUser{}, "Conflict", WithUser{}.Conflict(), MergingBase{}},
	{WithUser{}, "CIRed", WithUser{}.CIRed(), FixingCI{}},
	{WithUser{}, "Comments", WithUser{}.Comments(), Answering{}},
	{WithUser{}, "ReviewAsked", WithUser{}.ReviewAsked(), Reviewing{Review: 1}},
	{WithUser{}, "ParentMoved", WithUser{}.ParentMoved("abc123"), Restacking{Target: "abc123"}},
	{WithUser{}, "BaseChanged", WithUser{}.BaseChanged("main"), Retargeting{Base: "main"}},
	{MergingBase{}, "Clean", MergingBase{}.Clean(), HandingOver{}},
	{MergingBase{}, "Conflicted", MergingBase{}.Conflicted(conflict), Resolving{Conflict: conflict, Then: GatheringEvidence{}}},
	{FixingCI{}, "Explained", FixingCI{}.Explained(CIExplained{}), HandingOver{}},
	{Answering{}, "Answered", Answering{}.Answered(Answered{}), HandingOver{}},
	{Answering{}, "SplitChosen", Answering{}.SplitChosen(Answered{}), SplitChosen{}},
	{Restacking{Target: "abc123"}, "Clean", Restacking{Target: "abc123"}.Clean(), HandingOver{}},
	{Restacking{Target: "abc123"}, "Conflicted", Restacking{Target: "abc123"}.Conflicted(conflict), ResolvingRestack{Conflict: conflict}},
	{Retargeting{Base: "main"}, "Retargeted", Retargeting{Base: "main"}.Retargeted(), HandingOver{}},
	{Resolving{Then: Reviewing{Review: 2}}, "Resolved", Resolving{Then: Reviewing{Review: 2}}.Resolved(Resolved{}), Reviewing{Review: 2}},
	{Resolving{Conflict: conflict, Then: GatheringEvidence{}}, "ResolvedAfterReview", Resolving{Conflict: conflict, Then: GatheringEvidence{}}.ResolvedAfterReview(Resolved{}), JudgingResolution{Conflict: conflict, Then: GatheringEvidence{}}},
	{ResolvingRestack{}, "Resolved", ResolvingRestack{}.Resolved(Resolved{}), HandingOver{}},
	{ResolvingRestack{Conflict: conflict}, "ResolvedAfterReview", ResolvingRestack{Conflict: conflict}.ResolvedAfterReview(Resolved{}), JudgingResolution{Conflict: conflict, Then: HandingOver{}}},
	{JudgingResolution{Then: HandingOver{}}, "NoReview", JudgingResolution{Then: HandingOver{}}.NoReview(ResolutionJudged{}), HandingOver{}},
	{JudgingResolution{Then: HandingOver{}}, "NeedsReview", JudgingResolution{Then: HandingOver{}}.NeedsReview(ResolutionJudged{}), GatheringEvidence{ReviewOwed: true}},
	{Blocked{Question: "q1", Then: Answering{}}, "Answered", Blocked{Question: "q1", Then: Answering{}}.Answered("yes"), Answering{}},
	{BaseQuestion{Question: "q1", Then: HandingOver{}}, "Answered", BaseQuestion{Question: "q1", Then: HandingOver{}}.Answered(), HandingOver{}},
	{Stopped{Then: AddressingReview{Review: 2}}, "Released", Stopped{Then: AddressingReview{Review: 2}}.Released(), AddressingReview{Review: 2}},
	{Trying{}, "Concluded", Trying{}.Concluded(Concluded{}, "goal-lead"), WithReader{Reader: "goal-lead"}},
	{WithReader{Reader: "goal-lead"}, "Dismissed", WithReader{Reader: "goal-lead"}.Dismissed(), Delivered{}},

	// The moves any step of a kind can make.
	{Exhaling{}, "Asked", Asked(Exhaling{}, "q1"), Blocked{Question: "q1", Then: Exhaling{}}},
	{Reviewing{Review: 2}, "Conflicted", Conflicted(Reviewing{Review: 2}, conflict), Resolving{Conflict: conflict, Then: Reviewing{Review: 2}}},
	{HandingOver{}, "AskedBase", AskedBase(HandingOver{}, "q1"), BaseQuestion{Question: "q1", Then: HandingOver{}}},
	{FixingCI{}, "Stop", Stop(FixingCI{}), Stopped{Then: FixingCI{}}},
}

func TestMoves(t *testing.T) {
	for _, m := range moves {
		if !reflect.DeepEqual(m.got, m.want) {
			t.Errorf("%T.%s = %#v, want %#v", m.from, m.move, m.got, m.want)
		}
	}
}

// TestEveryMoveHasARow holds moves to the package's source: every method or
// function that returns one step is a move, and has a row.
func TestEveryMoveHasARow(t *testing.T) {
	pkg := checkedPackage(t)
	declared := declaredMoves(pkg)
	covered := map[string]bool{}
	for _, m := range moves {
		key, ok := moveKey(pkg, m)
		if !ok {
			t.Errorf("a row has %T.%s, which isn't a move", m.from, m.move)
		}
		covered[key] = true
	}
	for key := range declared {
		if !covered[key] {
			t.Errorf("%s has no row in moves", key)
		}
	}
}

// declaredMoves are the moves in the package's source, by where each is
// declared: "Type.Move", or "Move" for a function.
func declaredMoves(pkg *types.Package) map[string]bool {
	step := pkg.Scope().Lookup("Step").Type().Underlying().(*types.Interface)
	declared := map[string]bool{}
	isMove := func(f *types.Func) bool {
		res := f.Signature().Results()
		return res.Len() == 1 && types.AssignableTo(res.At(0).Type(), step)
	}
	for _, name := range pkg.Scope().Names() {
		switch o := pkg.Scope().Lookup(name).(type) {
		case *types.Func:
			if isMove(o) {
				declared[name] = true
			}
		case *types.TypeName:
			for f := range o.Type().(*types.Named).Methods() {
				if isMove(f) {
					declared[name+"."+f.Name()] = true
				}
			}
		}
	}
	return declared
}

// moveKey is where m's move is declared: on m.from's type or a type it
// embeds, or else as a function of the package.
func moveKey(pkg *types.Package, m move) (string, bool) {
	from := pkg.Scope().Lookup(reflect.TypeOf(m.from).Name())
	if from == nil {
		return "", false
	}
	if o, _, _ := types.LookupFieldOrMethod(from.Type(), false, pkg, m.move); o != nil {
		f, ok := o.(*types.Func)
		if !ok {
			return "", false
		}
		return f.Signature().Recv().Type().(*types.Named).Obj().Name() + "." + m.move, true
	}
	_, ok := pkg.Scope().Lookup(m.move).(*types.Func)
	return m.move, ok
}

// checkedPackage is this package as the type checker reads it from its
// source, leaving out the tests.
func checkedPackage(t *testing.T) *types.Package {
	t.Helper()
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, name := range slices.DeleteFunc(names, func(n string) bool { return strings.HasSuffix(n, "_test.go") }) {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check("worker", fset, files, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}
