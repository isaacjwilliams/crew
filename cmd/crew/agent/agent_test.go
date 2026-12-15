package agent_test

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

func TestTotalAddsUpEveryModelsSpend(t *testing.T) {
	u := agent.Usage{Models: map[string]agent.Spend{
		"":          {Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4, Dollars: 0.25},
		agent.Light: {Input: 10, CacheWrite: 20, CacheRead: 30, Output: 40, Dollars: 0.5},
	}}
	want := agent.Spend{Input: 11, CacheWrite: 22, CacheRead: 33, Output: 44, Dollars: 0.75}
	if got := u.Total(); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
