package agent_test

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// The Contract's checks name the obligations contract/agent/README.md lists,
// one each, in its order.
func TestTheContractsChecksNameTheReadmesObligations(t *testing.T) {
	readme, err := os.ReadFile("../../../contract/agent/README.md")
	if err != nil {
		t.Fatal(err)
	}
	var listed, named []string
	for _, m := range regexp.MustCompile(`(?m)^- \*\*(A\d+)\*\*`).FindAllSubmatch(readme, -1) {
		listed = append(listed, string(m[1]))
	}
	for _, check := range agent.Contract {
		named = append(named, check.Obligation)
	}
	if !slices.Equal(named, listed) {
		t.Errorf("the checks name %v, and the README lists %v", named, listed)
	}
}
