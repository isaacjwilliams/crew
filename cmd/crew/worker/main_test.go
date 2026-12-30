package worker

import (
	"os"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/testrun"
)

func TestMain(m *testing.M) {
	testrun.Start() // the tests run the go command
	os.Exit(m.Run())
}
