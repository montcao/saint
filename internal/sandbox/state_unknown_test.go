package sandbox

import "testing"

func TestUnrecognizedStateRemainsUnknown(t *testing.T) {
	for _, v := range []string{"", "starting", "unrecognized"} {
		if stateFromString(v) != StateUnknown {
			t.Fatalf("%q represented as stopped", v)
		}
	}
}
