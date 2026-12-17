package store

import "testing"

func TestEgressSnapshotCanonicalAndIsolated(t *testing.T) {
	p := &EgressPolicy{Version: 1, Allow: []string{" EXAMPLE.COM ", ".example.org", "example.com"}, Unknown: "deny"}
	a, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	b, err := (&EgressPolicy{Version: 1, Allow: []string{"*.example.org", "example.com"}, Unknown: "deny"}).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if a.Identity != b.Identity {
		t.Fatal("equivalent policies have different identity")
	}
	p.Allow[0] = "changed.com"
	if a.Allow[1] != "example.com" {
		t.Fatal("snapshot aliases caller")
	}
	a.Unknown = "ask"
	if _, err := a.Snapshot(); err == nil {
		t.Fatal("accepted modified snapshot")
	}
}
func TestEgressSnapshotRejectsMalformed(t *testing.T) {
	for _, rule := range []string{"", "*", "a/b", "a?secret", "a:443", "*example.com", "a..com", "-a.com"} {
		if _, err := (&EgressPolicy{Version: 1, Allow: []string{rule}, Unknown: "deny"}).Snapshot(); err == nil {
			t.Fatalf("accepted %q", rule)
		}
	}
	for _, p := range []*EgressPolicy{{Version: 2, Unknown: "deny"}, {Version: 1, Unknown: "allow"}} {
		if _, err := p.Snapshot(); err == nil {
			t.Fatal("accepted invalid policy")
		}
	}
}
