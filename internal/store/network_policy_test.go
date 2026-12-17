package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scopedStore(t *testing.T) (*Store, Session) {
	t.Helper()
	st := New(t.TempDir())
	p, err := NewEgressPolicy("deny", "none", []string{"allowed.example"})
	if err != nil {
		t.Fatal(err)
	}
	row := Session{ID: "scoped01", Network: "isolated", EgressPolicy: p}
	if err := st.AddSession(row); err != nil {
		t.Fatal(err)
	}
	return st, row
}

func TestEgressPolicyRecordRejectsOlderWriterAndMissingRecord(t *testing.T) {
	for _, mode := range []string{"dropped-field", "changed-policy", "missing-record", "malformed-record", "partial-record", "extra-json", "oversized-record", "symlink", "hardlink", "public-mode", "directory-alias"} {
		t.Run(mode, func(t *testing.T) {
			st, row := scopedStore(t)
			path := st.policyRecordPath(row.ID)
			var err error
			switch mode {
			case "dropped-field":
				row.EgressPolicy = nil
				data, _ := json.Marshal([]Session{row})
				err = os.WriteFile(st.paths.SessionsPath, data, 0o600) // simulate an older writer
			case "changed-policy":
				row.EgressPolicy, _ = NewEgressPolicy("deny", "none", []string{"other.example"})
				data, _ := json.Marshal([]Session{row})
				err = os.WriteFile(st.paths.SessionsPath, data, 0o600)
			case "missing-record":
				err = os.Remove(path)
			case "malformed-record":
				err = os.WriteFile(path, []byte(`{}`), 0o600)
			case "partial-record":
				err = os.WriteFile(path, []byte(`{"version":1`), 0o600)
			case "extra-json":
				data, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				err = os.WriteFile(path, append(data, []byte(`{}`)...), 0o600)
			case "oversized-record":
				err = os.WriteFile(path, []byte(strings.Repeat("x", maxPolicyRecord+1)), 0o600)
			case "symlink":
				target := filepath.Join(t.TempDir(), "record")
				if e := os.Rename(path, target); e != nil {
					t.Fatal(e)
				}
				err = os.Symlink(target, path)
			case "hardlink":
				err = os.Link(path, filepath.Join(t.TempDir(), "alias"))
			case "public-mode":
				err = os.Chmod(path, 0o644)
			case "directory-alias":
				dir := filepath.Dir(path)
				target := dir + "-moved"
				if e := os.Rename(dir, target); e != nil {
					t.Fatal(e)
				}
				err = os.Symlink(target, dir)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.LoadSessions(); err == nil {
				t.Fatal("uncertain scoped state loaded")
			}
			if err := st.SaveSessions([]Session{row}); err == nil {
				t.Fatal("uncertain scoped state saved or repaired")
			}
		})
	}
}

func TestEgressPolicyRecordRetainedAndIdentityNotReused(t *testing.T) {
	st, row := scopedStore(t)
	if err := st.UpdateSession(row.ID, func(s *Session) { s.Name = "renamed" }); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RemoveSession(row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.policyRecordPath(row.ID)); err != nil {
		t.Fatal("policy identity lost on removal", err)
	}
	if err := st.AddSession(row); err == nil {
		t.Fatal("retained identity reused")
	}
	row.EgressPolicy = nil
	if err := st.AddSession(row); err == nil {
		t.Fatal("retained identity reused as legacy")
	}
	if err := st.AddSession(Session{ID: "legacy01"}); err != nil {
		t.Fatal("ordinary legacy session blocked", err)
	}
	rows, err := st.LoadSessions()
	if err != nil || len(rows) != 1 || rows[0].EgressPolicy != nil {
		t.Fatal("legacy state changed")
	}
}
