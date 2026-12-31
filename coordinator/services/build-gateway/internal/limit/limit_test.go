package limit

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestOneCallerDoesNotTakeThePlaceOfAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Callers
		for who, most := range map[string]int{"one": OfOne, "": OfUnknown} {
			for n := range most + 1 {
				if c.Full(who) != (n == most) || c.Allow(who) != (n < most) {
					t.Fatalf("%q, number %d", who, n+1)
				}
			}
		}
		if !c.Allow("two") {
			t.Error("another caller is refused")
		}
		time.Sleep(10 * time.Minute)
		if !c.Allow("one") {
			t.Error("the same one is refused ten minutes later")
		}
	})
}
