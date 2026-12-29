package box

import (
	"testing"
	"time"
)

func TestStartupTime(t *testing.T) {
	needPodman(t)
	for _, n := range []Net{NetNone, NetPackages} {
		run(t, Spec{Net: n}, "true")
		s := time.Now()
		run(t, Spec{Net: n}, "true")
		t.Logf("net %d: %v", n, time.Since(s).Round(10*time.Millisecond))
	}
}
