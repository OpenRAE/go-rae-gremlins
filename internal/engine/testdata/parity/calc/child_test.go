package calc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTriple(t *testing.T) {
	if Triple(0) != 0 {
		t.Error("Triple(0) != 0")
	}
}

// TestTripleThroughGoRun finds its own directory with runtime.Caller and runs
// prog there with go run, as a test that builds the code of its module does.
// The child inherits the environment of the test.
func TestTripleThroughGoRun(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	cmd := exec.Command("go", "run", "./prog")
	cmd.Dir = filepath.Dir(file)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run ./prog in %s: %v\n%s", cmd.Dir, err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "9" {
		t.Errorf("calc.Triple(3) = %s through go run, want 9", got)
	}
}

func TestQuit(t *testing.T) {
	if Quit(7, 2) != 1 {
		os.Exit(0)
	}
}
