package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFleetHistoryPath(t *testing.T) {
	for data, want := range map[string]string{
		"dir/dinis.json":  "dir/dinis.history.json",
		"dir/dinis":       "dir/dinis.history.json",
		"dir.d/other.db":  "dir.d/other.history.json",
		"x.history.json":  "x.history.history.json",
		"dir/dinis.state": "dir/dinis.history.json",
	} {
		if got := (&Store{filePath: data}).FleetHistoryPath(); got != want {
			t.Errorf("%s: %s, expected %s", data, got, want)
		}
	}
}

// Only the owner can read the history file, also if a temporary file with other rights is
// left from an earlier run.
func TestFleetHistoryFileHasMode0600(t *testing.T) {
	s := &Store{filePath: filepath.Join(t.TempDir(), "dinis.json")}
	tmp := s.FleetHistoryPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte("left"), 0666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, 0666); err != nil {
		t.Fatal(err)
	}
	want := []FleetSample{{Time: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Up: 1, Down: 2, Pending: 3}}

	if err := s.SaveFleetHistory(want); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(s.FleetHistoryPath())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v, %v", info.Mode(), err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("the temporary file is left: %v", err)
	}
	got, err := s.LoadFleetHistory()
	if err != nil || len(got) != 1 || got[0] != want[0] {
		t.Errorf("%v, %v", got, err)
	}
}

func TestNoFleetHistoryFile(t *testing.T) {
	s := &Store{filePath: filepath.Join(t.TempDir(), "dinis.json")}
	if got, err := s.LoadFleetHistory(); got != nil || err != nil {
		t.Errorf("%v, %v", got, err)
	}
}
