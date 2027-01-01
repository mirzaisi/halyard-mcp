package update

import (
	"os"
	"strings"
	"testing"
)

// stubEnv makes the test program a stand-in setup: started with it, the
// program writes its arguments to that file and ends. Nothing is installed.
const stubEnv = "HALYARD_TEST_UPDATE_STUB_OUT"

func TestMain(m *testing.M) {
	if out := os.Getenv(stubEnv); out != "" {
		_ = os.WriteFile(out, []byte(strings.Join(os.Args[1:], " ")), 0o600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}
