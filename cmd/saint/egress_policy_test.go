package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadEgressPolicy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	for _, body := range []string{`{"version":1,"allow":[],"deny":[],"unknown":"deny"}`, `{"version":1,"unknown":"ask"}`, `{"version":1,"unknown":"deny","extra":true}`, `{"version":1,"unknown":"deny"} {}`, strings.Repeat(" ", 65537)} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		p, err := readEgressPolicy(path)
		if body == `{"version":1,"allow":[],"deny":[],"unknown":"deny"}` {
			if err != nil || p.Identity == "" {
				t.Fatalf("valid: %v", err)
			}
		} else if err == nil {
			t.Fatal("accepted invalid file")
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readEgressPolicy(link); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestDecodeEgressPolicyBoundsActualRead(t *testing.T) {
	body := `{"version":1,"unknown":"deny"}`
	body += strings.Repeat(" ", 65537-len(body))
	if _, err := decodeEgressPolicy(strings.NewReader(body)); err == nil {
		t.Fatal("accepted oversized data after valid JSON")
	}
}
