package main

// Reading a git remote that may be out of reach (plans/worker-state-machine.md,
// "When origin is out of reach"). One that refuses fails at once. One that never
// answers would hold crew for the minutes a fetch or a push may rightly take, so crew
// first asks it for a single ref, which has a short limit.

import (
	"errors"
	"fmt"
)

// asksRemote asks the remote of dir's repo for one ref. It fails with what git said
// when the remote refuses, and with timedOut when it doesn't answer.
func asksRemote(dir, remote string) error {
	out, err := gitCombined(dir, "ls-remote", remote, "HEAD")
	switch {
	case unanswered(err):
		return remoteError{fmt.Sprintf("%s didn't answer within %s", remote, gitLsRemoteLimit), err}
	case err != nil:
		return remoteError{whatGitSaid(string(out), err), err}
	}
	return nil
}

// fetchOrigin runs git fetch --quiet origin with args in dir, once origin has shown that
// it answers. It fails as asksRemote does.
func fetchOrigin(dir string, args ...string) error {
	if err := asksRemote(dir, "origin"); err != nil {
		return err
	}
	if out, err := gitCombined(dir, append([]string{"fetch", "--quiet", "origin"}, args...)...); err != nil {
		return remoteError{whatGitSaid(string(out), err), err}
	}
	return nil
}

// unanswered says whether err is a call's that crew stopped at its limit: what it asked
// never answered.
func unanswered(err error) bool { return errors.As(err, new(timedOut)) }

// remoteError is a git command's failure on a remote, told by what git said.
type remoteError struct {
	said string
	err  error
}

func (e remoteError) Error() string { return e.said }
func (e remoteError) Unwrap() error { return e.err }
