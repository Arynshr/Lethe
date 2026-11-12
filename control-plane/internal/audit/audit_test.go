package audit

import (
	"strings"
	"testing"
	"time"
)

func TestActionsAvoidErasureWording(t *testing.T) {
	for _, a := range Actions() {
		for _, bad := range []string{"erase", "delete", "complian"} {
			if strings.Contains(a, bad) {
				t.Errorf("action %q implies erasure/compliance wording", a)
			}
		}
	}
}

func TestAggregatorBoundsFlood(t *testing.T) {
	now := time.Unix(0, 0)
	a := NewAggregator(time.Minute, func() time.Time { return now })
	admitted, total := 0, 0
	for i := 0; i < 1000; i++ {
		if ok, n := a.Admit(RevokedTokenUse, "src"); ok {
			admitted++
			total += n
		}
	}
	if admitted != 1 || total != 1 {
		t.Fatalf("admitted=%d total=%d", admitted, total)
	}
	now = now.Add(2 * time.Minute)
	if ok, n := a.Admit(RevokedTokenUse, "src"); !ok || n != 1000 {
		t.Fatalf("window roll: ok=%v n=%d (999 suppressed events plus this one)", ok, n)
	}
}
