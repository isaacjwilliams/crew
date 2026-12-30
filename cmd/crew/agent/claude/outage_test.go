package claude_test

import (
	"errors"
	"io"
	"os/exec"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// signedOut is the recording of a call with no login.
const signedOut = "testdata/signed-out"

// A call with no login ends its turn at once, saying it had no service.
func TestACallSignedOutEndsForWantOfItsService(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	r := recorded(t, recordedCase{dir: signedOut, model: "haiku", calls: []callCase{{
		prompt: `Return the reply "ok".`,
		fails:  true,
	}}})[0]
	got, ok := errors.AsType[agent.NoService](r.last(t).Err)
	if want := "Not logged in · Please run /login"; !ok || got.Why != want {
		t.Errorf("the turn ended with %#v, want an agent.NoService saying %q", r.last(t).Err, want)
	}
}

// With no network, a call tries its request again for minutes before its turn
// ends (178 seconds on 2.1.354), longer than a live check waits. Its events say
// so from the first retry, where this recording cuts it.
func TestACallOfflineSaysItIsRetrying(t *testing.T) {
	rc := recordedCase{dir: "testdata/offline", model: "haiku", calls: []callCase{{
		prompt: `Return the reply "ok".`,
		steps:  []step{{when: requestRetries, cut: true}},
	}}}
	rs, err := rc.current(t, *record, func() player { return &offlineClaude{} })
	if err != nil {
		t.Fatal(err)
	}
	if events := rs[0].events(t); !slices.Contains(events, agent.Event(agent.Retrying{})) {
		t.Errorf("the call's events are %+v, want one that says it's retrying", events)
	}
}

// offlineClaude plays the real claude in a network namespace of its own, which
// reaches nothing.
type offlineClaude struct{ realClaude }

func (p *offlineClaude) start(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		return nil, nil, err
	}
	cmd.Args = append([]string{"unshare", "-rn", "--"}, cmd.Args...)
	cmd.Path = unshare
	return p.realClaude.start(cmd, g)
}
