package main

import (
	"testing"
	"time"
)

// fetchOrigin tells an origin that crew can't reach, or that never answers, from one that
// answers and lacks what crew asked for.
func TestFetchOriginSaysHowOriginFailed(t *testing.T) {
	for name, c := range map[string]struct {
		breaks               func(t *testing.T, repo gitRepo)
		branch               string
		fails                bool
		answered, unanswered bool
	}{
		"origin has the branch":   {branch: "main"},
		"origin lacks the branch": {branch: "nowhere", fails: true, answered: true},
		"origin refuses":          {breaks: func(t *testing.T, repo gitRepo) { cutOff(repo) }, branch: "main", fails: true},
		"origin never answers": {breaks: func(t *testing.T, repo gitRepo) {
			shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
			repo.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
		}, branch: "main", fails: true, unanswered: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			if c.breaks != nil {
				c.breaks(t, gitRepo{t, f.repo})
			}
			err := fetchOrigin(f.repo, c.branch)
			if (err != nil) != c.fails || answered(err) != c.answered || unanswered(err) != c.unanswered {
				t.Errorf("fetchOrigin = %v, answered %v, unanswered %v; want it to fail: %v, answered %v, unanswered %v",
					err, answered(err), unanswered(err), c.fails, c.answered, c.unanswered)
			}
		})
	}
}
