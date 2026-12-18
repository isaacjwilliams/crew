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

func TestMinusTakesEachKindOfTokenAndTheDollarsApart(t *testing.T) {
	s := agent.Spend{Input: 10, CacheWrite: 20, CacheRead: 30, Output: 40, Dollars: 0.75}
	o := agent.Spend{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4, Dollars: 0.25}
	want := agent.Spend{Input: 9, CacheWrite: 18, CacheRead: 27, Output: 36, Dollars: 0.5}
	if got := s.Minus(o); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestTokensCountsEveryKindButNotTheDollars(t *testing.T) {
	s := agent.Spend{Input: 1, CacheWrite: 20, CacheRead: 300, Output: 4000, Dollars: 0.5}
	if got := s.Tokens(); got != 4321 {
		t.Errorf("Tokens = %d, want 4321", got)
	}
}
