package claude

import (
	"os"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/testrun"
)

func TestMain(m *testing.M) {
	testrun.Start() // -record starts real calls
	os.Exit(m.Run())
}
