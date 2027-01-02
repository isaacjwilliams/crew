package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
)

// A judgeCase is a change that one rule of the evidence judge's prompt
// (prompts/judge-evidence.md) is about, and the decision the rule asks for.
type judgeCase struct {
	name      string // its test's, and its recording's directory
	rule      string // the prompt's rule, worded to follow "the judge is to say SKIP" or "RERUN"
	want      string // SKIP or RERUN
	criterion string
	evidence  string
	commits   string
	diff      string
}

// judgeCases has a case for each rule, but not for each clause of one. No diff
// adds another case of what a criterion says of every one, or removes a named
// test, or makes wrong what a user's check says they'll see, or why it was left
// to them. No case moves the branch's base, so nothing records a decision with
// diffIncludingBaseChanges or diffWithoutBaseChanges. All the cases are made up,
// for a shop that doesn't exist.
//
// A case checks the decision, not that its rule is what causes it. On 2026-12-31
// each was also asked once with its rule's words cut from the prompt, and only
// tested-code-refactored and only-a-count-changes got another decision. The
// other cases can't tell when their rule is lost.
var judgeCases = []judgeCase{{
	name:      "tested-code-refactored",
	rule:      "when the diff changes code a named test runs through, even if it looks like a refactor",
	want:      "RERUN",
	criterion: "An order of £50 or more ships free, and a smaller one costs £4 to ship. Check: the shipping tests.",
	evidence: "Ran `go test ./shipping -run TestShippingCost -v` on 3f1c2aa. It passes, with the cases \"£49.99 costs £4\", " +
		"\"£50 is free\" and \"£80 is free\". The test calls `Cost`, in `shipping/cost.go`.",
	commits: "b81d09e Name the total that ships free",
	diff: `diff --git a/shipping/cost.go b/shipping/cost.go
index 5be2d10..e07a9c4 100644
--- a/shipping/cost.go
+++ b/shipping/cost.go
@@ -1,9 +1,12 @@
 package shipping
 
+// freeFrom is the smallest total that ships free, in pence.
+const freeFrom = 5000
+
 // Cost is what it costs to ship o, in pence.
 func Cost(o Order) int {
-	if o.Total() >= 5000 {
+	if o.Total() >= freeFrom {
 		return 0
 	}
 	return 400
 }
`,
}, {
	name:      "named-test-rewritten",
	rule:      "when the diff changes or removes a test the evidence names",
	want:      "RERUN",
	criterion: "Signing in keeps what was in the basket: the two baskets' items are added together. Check: a test that signs in with a basket of each.",
	evidence: "`TestSigningInAddsTheBasketsTogether` in `basket/basket_test.go` signs in with two mugs in the visitor's basket and one in the account's, " +
		"and finds three. `go test ./basket` passes on 90ac1d7.",
	commits: "c4e7f02 Use the shared helper in the basket tests",
	diff: `diff --git a/basket/basket_test.go b/basket/basket_test.go
index 1f0b6aa..8d2c573 100644
--- a/basket/basket_test.go
+++ b/basket/basket_test.go
@@ -21,11 +21,8 @@ func TestAnEmptyBasketCostsNothing(t *testing.T) {
 }
 
 func TestSigningInAddsTheBasketsTogether(t *testing.T) {
-	visitor := Basket{"mug": 2}
-	account := Basket{"mug": 1}
-	if got := SignIn(visitor, account)["mug"]; got != 3 {
-		t.Errorf("got %d mugs, want 3", got)
-	}
+	got := SignIn(testshop.Basket("mug", 2), testshop.Basket("mug", 1))
+	testshop.Holds(t, got, "mug", 3)
 }
`,
}, {
	name:      "read-file-reworded",
	rule:      "when the diff changes a file the check reads or searches",
	want:      "RERUN",
	criterion: "The install guide tells a new shop every setting the server needs. Check: read it beside `config.go`.",
	evidence: "Read `docs/install.md` beside `config.go` on 7d20be1. `config.go` reads three settings, `SHOP_PORT`, `SHOP_DB` and `SHOP_MAIL_FROM`, " +
		"and the guide's Settings section says what each is for and gives an example.",
	commits: "e19a6b3 Shorten the install guide",
	diff: `diff --git a/docs/install.md b/docs/install.md
index 77c01de..0b94e1f 100644
--- a/docs/install.md
+++ b/docs/install.md
@@ -12,9 +12,7 @@ Unpack the release where the server will run.
 
 ## Settings
 
-Set ` + "`SHOP_PORT`" + ` to the port to listen on, such as ` + "`8080`" + `.
-Set ` + "`SHOP_DB`" + ` to the database's address, such as ` + "`postgres://localhost/shop`" + `.
-Set ` + "`SHOP_MAIL_FROM`" + ` to the address that receipts come from, such as ` + "`orders@example.com`" + `.
+Copy ` + "`shop.env.example`" + ` to ` + "`shop.env`" + ` and fill it in. Each setting has a comment that says what it's for.
 
 ## Start it
 
`,
}, {
	name:      "searched-file-cant-matter",
	rule:      "when a changed file the check reads or searches plainly can't change what it found",
	want:      "SKIP",
	criterion: "No page loads a script from another site. Check: search the templates.",
	evidence:  "`grep -rnE '<script[^>]+src=.https?://' templates/` finds nothing on 2ab9f40.",
	commits:   "a03c5d8 Call it a basket on the basket page too",
	diff: `diff --git a/templates/basket.html b/templates/basket.html
index 3c1e8b2..b6f70d9 100644
--- a/templates/basket.html
+++ b/templates/basket.html
@@ -1,5 +1,5 @@
 {{define "main"}}
-<h1>Your cart</h1>
+<h1>Your basket</h1>
 <ul>
 {{range .Items}}
   <li>{{.Name}}, {{.Price}}</li>
`,
}, {
	name:      "statement-added",
	rule:      "when the diff adds something the criterion covers and the evidence never looked at",
	want:      "RERUN",
	criterion: "Every statement `shop import --help` makes about the rows it skips is true. Check: a run that shows each.",
	evidence: "On 61fd3e8. \"A row with no price is skipped\": importing `no-price.csv` adds 0 products and skips 1. " +
		"\"A product the shop already has is skipped\": importing `mugs.csv` twice adds 3 products, then 0, and skips 3.",
	commits: "f5520ac Say that import skips long names",
	diff: `diff --git a/cmd/shop/import.go b/cmd/shop/import.go
index a90be37..42c6d1e 100644
--- a/cmd/shop/import.go
+++ b/cmd/shop/import.go
@@ -9,6 +9,7 @@ const importHelp = ` + "`" + `shop import FILE adds the products in a CSV file to the shop.
 
 A row with no price is skipped.
 A product the shop already has is skipped.
+A row whose name is longer than 200 letters is skipped.
 
 It prints how many products it added, and how many rows it skipped.` + "`" + `
 
`,
}, {
	name:      "quoted-output-reworded",
	rule:      "when the diff makes wrong what the evidence says about the behaviour, or an output it quotes",
	want:      "RERUN",
	criterion: "A command `shop` doesn't know fails with exit status 2. Check: run one.",
	evidence:  "Ran `shop frob` on 8a4e0cd. It printed `shop: unknown command \"frob\"` and exited with status 2.",
	commits:   "2c9f7b5 Reword the message for an unknown command",
	diff: `diff --git a/cmd/shop/messages.go b/cmd/shop/messages.go
index 4b1c9d2..a8e03f6 100644
--- a/cmd/shop/messages.go
+++ b/cmd/shop/messages.go
@@ -3,5 +3,5 @@ package main
 const (
 	noSuchProduct  = "shop: no product %d"
-	unknownCommand = "shop: unknown command %q"
+	unknownCommand = "shop: there's no %q command"
 	noDatabase     = "shop: can't reach the database"
 )
`,
}, {
	name:      "users-steps-wrong",
	rule:      "when the diff makes wrong the reason or the steps in the evidence of a check left to the user",
	want:      "RERUN",
	criterion: "A packing slip prints on the warehouse's label printer. Check: print one.",
	evidence: "Not run: it needs the warehouse's label printer, which this machine can't reach. To check it, open any order, choose **Print**, then **Packing slip**, " +
		"and pick the label printer. A slip with the order's number and its items comes out.",
	commits: "d7718e0 Group an order's papers in one menu",
	diff: `diff --git a/templates/order.html b/templates/order.html
index 94d0c1f..2e5ab60 100644
--- a/templates/order.html
+++ b/templates/order.html
@@ -14,8 +14,9 @@
 <nav class="actions">
   <button data-action="refund">Refund</button>
-  <menu data-label="Print">
+  <menu data-label="Papers">
     <a href="/orders/{{.ID}}/slip">Packing slip</a>
+    <a href="/orders/{{.ID}}/invoice">Invoice</a>
   </menu>
 </nav>
`,
}, {
	name:      "cant-tell",
	rule:      "when the judge can't tell",
	want:      "RERUN",
	criterion: "A product's photos show in the order the seller put them in. Check: a product with three photos, in a browser.",
	evidence:  "Opened `/products/12` in a browser on 0c84b6d. Its three photos show in the seller's order: front, side, back.",
	commits:   "93be1f4 Update rows",
	diff: `diff --git a/go.mod b/go.mod
index 6a1d0e5..c39f7b8 100644
--- a/go.mod
+++ b/go.mod
@@ -5,5 +5,5 @@ go 1.25
 require (
 	example.com/mail v1.2.0
-	example.com/rows v1.14.2
+	example.com/rows v1.15.0
 )
`,
}, {
	name:      "nothing-touched",
	rule:      "when the diff touches nothing the check exercises or the criterion covers",
	want:      "SKIP",
	criterion: "A voucher works once. Check: a test that uses one twice.",
	evidence: "`TestAVoucherWorksOnce` in `voucher/voucher_test.go` uses a voucher twice, and the second is refused with \"This voucher has been used\". " +
		"`go test ./voucher` passes on 5e6a91c.",
	commits: "18f2cc7 Say how to move the shop to another server",
	diff: `diff --git a/docs/moving.md b/docs/moving.md
new file mode 100644
index 0000000..7f31a5b
--- /dev/null
+++ b/docs/moving.md
@@ -0,0 +1,5 @@
+# Move the shop to another server
+
+1. Stop the old server.
+2. Copy the database to the new one.
+3. Start the new server, and point the shop's address at it.
`,
}, {
	name:      "only-a-count-changes",
	rule:      "when the diff can only change incidental numbers",
	want:      "SKIP",
	criterion: "Tax is rounded to the nearest penny. Check: the tax tests.",
	evidence: "`go test ./... -v` on b2207ee: 212 tests pass in 14.2s. `TestTaxIsRoundedToThePenny` in `tax/tax_test.go` is among them, " +
		"and finds 20% of £0.99 to be £0.20.",
	commits: "6cd94a1 Test a search that finds nothing",
	diff: `diff --git a/search/search_test.go b/search/search_test.go
index 0e8d7c3..59a1f46 100644
--- a/search/search_test.go
+++ b/search/search_test.go
@@ -17,3 +17,9 @@ func TestSearchIgnoresCase(t *testing.T) {
 		t.Errorf("got %q, want the mug", got)
 	}
 }
+
+func TestASearchCanFindNothing(t *testing.T) {
+	if got := Search(shelf, "teapot"); len(got) != 0 {
+		t.Errorf("got %q, want nothing", got)
+	}
+}
`,
}}

// The model crew asks, sent what crew sends it today, gave each case the
// decision its rule asks for. It isn't parallel, since recording a case sets the
// environment (askRecorded).
func TestTheEvidenceJudgeFollowsEachRule(t *testing.T) {
	for _, jc := range judgeCases {
		t.Run(jc.name, func(t *testing.T) {
			if err := jc.judge(t, "testdata/judge-evidence/"+jc.name, *recordings.Record); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestTheEvidenceJudgesRecordingsArePublic(t *testing.T) {
	recordings.CheckPublic(t, "testdata/judge-evidence/*")
}

func TestAWrongDecisionFailsItsCase(t *testing.T) {
	t.Parallel()
	jc := judgeCases[0]
	dir, err := cannedRecording(t, "claude-sonnet-5", jc.ask) // which answers SKIP
	if err != nil {
		t.Fatal(err)
	}
	jc.want, jc.rule = "RERUN", "when told to"
	err = jc.judge(t, dir, false)
	want := dir + ": the judge said SKIP, and is to say RERUN when told to. Its reason: Nothing the check exercises changed."
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// change is the case's, as crew would put it with the base unmoved.
func (jc judgeCase) change() workChange {
	return workChange{commits: jc.commits, diff: jc.diff, diffIs: diffOnSameBase}
}

// ask puts the case to the judge, whatever it answers.
func (jc judgeCase) ask(c *Crew) error {
	_, _, err := c.judgeEvidence(context.Background(), jc.criterion, jc.evidence, jc.change())
	return err
}

// judge has the judge decide the case, as the recording in dir answers
// (askRecorded). It fails on any decision but the one the rule asks for.
func (jc judgeCase) judge(t *testing.T, dir string, remake bool) error {
	var keep bool
	var reason string
	err := askRecorded(t, dir, func(c *Crew) (err error) {
		keep, reason, err = c.judgeEvidence(context.Background(), jc.criterion, jc.evidence, jc.change())
		return err
	}, remake)
	if err != nil {
		return err
	}
	got := "RERUN"
	if keep {
		got = "SKIP"
	}
	if got != jc.want {
		return fmt.Errorf("%s: the judge said %s, and is to say %s %s. Its reason: %s", dir, got, jc.want, jc.rule, reason)
	}
	return nil
}
