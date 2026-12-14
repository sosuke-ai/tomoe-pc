package gpu

import (
	"strings"
	"testing"
)

func TestEnoughMemory(t *testing.T) {
	if ok, why := enoughMemory(4096, 4096); !ok {
		t.Errorf("exactly enough: %s", why)
	}
	if ok, why := enoughMemory(1500, 4096); ok || !strings.Contains(why, "1500 MB") {
		t.Errorf("enoughMemory(1500, 4096) = %v, %q", ok, why)
	}
}

// Whatever this machine has, asking must not crash, and a no has a reason.
func TestUsable(t *testing.T) {
	ok, why := Usable(1)
	t.Logf("usable %v: %s", ok, why)
	if ok != (why == "") {
		t.Errorf("Usable = %v, %q", ok, why)
	}
}
