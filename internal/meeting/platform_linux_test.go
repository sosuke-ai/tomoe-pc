package meeting

import (
	"os"
	"testing"
)

func TestParentPID(t *testing.T) {
	if got := parentPID(os.Getpid()); got != os.Getppid() {
		t.Errorf("parentPID(self) = %d, want %d", got, os.Getppid())
	}
	if got := parentPID(-5); got != 0 {
		t.Errorf("parentPID(-5) = %d", got)
	}
}
