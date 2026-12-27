package main

// The diagnosis AddressingReview's call gives when a pass of automated review ends
// with fixes that still need a review: why review didn't settle.

import (
	"errors"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// diagnosisTold tells AddressingReview's call that the review it works through is
// the last its pass may run, what the pass's earlier reviews found, and how to
// diagnose why review didn't settle. It's "" while the pass has a review left.
func (d driver) diagnosisTold(records []Record) (string, error) {
	_, left, err := d.nextInPass()
	if err != nil || left {
		return "", err
	}
	text, err := prompts.ReadFile("prompts/diagnosing.md")
	if err != nil {
		return "", err
	}
	earlier, err := foundEarlierInPass(records)
	if err != nil {
		return "", err
	}
	return fillIn(string(text), map[string]string{"TASK": d.task.ID(), "EARLIER_FINDINGS": earlier}), nil
}

// foundEarlierInPass lists what the pass's reviews before the one in hand found, and
// how each finding was settled.
func foundEarlierInPass(records []Record) (string, error) {
	earlier, _, err := reviewInHand(records)
	if err != nil {
		return "", err
	}
	var inPass []int
	if passes := reviewPasses(records); len(passes) > 0 {
		inPass = numbersOf(passes[len(passes)-1].reviews)
	}
	var found []string
	for _, review := range earlier {
		if !slices.Contains(inPass, review.AutomatedReview().Number) {
			continue
		}
		for _, defect := range review.defects() {
			found = append(found, "- "+defect.settledAs())
		}
	}
	if len(found) == 0 {
		return "- nothing: no earlier review in this pass raised a finding.", nil
	}
	return strings.Join(found, "\n"), nil
}

// checkDiagnosis checks that r says why review didn't settle when its pass ends with
// fixes that still need a review. settled is the review with r's outcomes.
func (d driver) checkDiagnosis(settled AutomatedReview, r worker.ReviewAddressed) error {
	if !settled.fixedMustOrShouldFix() || strings.TrimSpace(r.Diagnosis) != "" {
		return nil
	}
	_, left, err := d.nextInPass()
	if err != nil || left {
		return err
	}
	return errors.New("it fixes a must fix or should fix for the last review the pass may run, but gives no `diagnosis`: say why review didn't settle, with what the pass's findings have in common, what in the brief or the design led to them, and a way out")
}
