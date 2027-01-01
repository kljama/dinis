package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A hook of git and "git rebase --exec" run the tests with GIT_ variables that name the
// repository of the developer. These tests use repositories in temporary directories only.

// callerRepository makes a repository with one commit in a temporary directory. It stands
// for the repository of the developer. state reads its configuration, its index and its
// branch from the files.
func callerRepository(t *testing.T) (dir string, state func() string) {
	t.Helper()
	dir = t.TempDir()
	newRepository(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "own.txt"), []byte("own\n"), 0600); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir)
	return dir, func() string {
		var s strings.Builder
		for _, name := range []string{"config", "index", "refs/heads/main"} {
			data, err := os.ReadFile(filepath.Join(dir, ".git", name))
			if err != nil {
				t.Fatal(err)
			}
			s.Write(data)
		}
		return s.String()
	}
}

// developerSettings are settings of a developer that must not reach the fixtures. Each
// one gets the directory of the repository of the developer.
var developerSettings = []struct {
	name string
	env  func(t *testing.T, dir string) map[string]string
}{
	{"GIT_DIR, as in a hook of a linked worktree", func(_ *testing.T, dir string) map[string]string {
		return map[string]string{"GIT_DIR": filepath.Join(dir, ".git")}
	}},
	{"GIT_INDEX_FILE, as in a pre-commit hook", func(_ *testing.T, dir string) map[string]string {
		return map[string]string{"GIT_INDEX_FILE": filepath.Join(dir, ".git", "index")}
	}},
	{"GIT_DIR, GIT_WORK_TREE and GIT_INDEX_FILE", func(_ *testing.T, dir string) map[string]string {
		return map[string]string{"GIT_DIR": filepath.Join(dir, ".git"), "GIT_WORK_TREE": dir,
			"GIT_INDEX_FILE": filepath.Join(dir, ".git", "index")}
	}},
	{"a template with a hook that fails", func(t *testing.T, _ string) map[string]string {
		template := t.TempDir()
		writeFile(t, filepath.Join(template, "hooks", "pre-commit"), "#!/bin/sh\nexit 1\n", 0700)
		return map[string]string{"GIT_TEMPLATE_DIR": template}
	}},
	{"a global list of ignored files", func(t *testing.T, _ string) map[string]string {
		config := t.TempDir()
		writeFile(t, filepath.Join(config, "git", "ignore"), "*_test.go\n", 0600)
		return map[string]string{"XDG_CONFIG_HOME": config}
	}},
}

func writeFile(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func TestScriptFixturesIgnoreTheSettingsOfTheDeveloper(t *testing.T) {
	good := map[string]string{"fixture_test.go": benchmarkFile("100", "64")}
	for _, c := range developerSettings {
		t.Run(c.name, func(t *testing.T) {
			dir, state := callerRepository(t)
			before := state()
			for name, value := range c.env(t, dir) {
				t.Setenv(name, value)
			}
			status, out := script(t, good, nil, "-time-percent=100000")
			if status != 0 {
				t.Errorf("status %d, expected 0\n%s", status, out)
			}
			if state() != before {
				t.Error("the repository of the developer changed")
			}
		})
	}
}

// The script measures the repository of the current directory, also when the GIT_
// variables name another one, and it changes neither of the two.
func TestScriptUsesTheRepositoryOfItsDirectory(t *testing.T) {
	good := map[string]string{"fixture_test.go": benchmarkFile("100", "64")}
	other, state := callerRepository(t)
	before := state()
	for _, variable := range []string{
		"GIT_DIR=" + filepath.Join(other, ".git"),
		"GIT_WORK_TREE=" + other,
		"GIT_OBJECT_DIRECTORY=" + filepath.Join(other, ".git", "objects"),
	} {
		name, _, _ := strings.Cut(variable, "=")
		t.Run(name, func(t *testing.T) {
			status, out := script(t, good, nil, "-time-percent=100000", variable)
			if status != 0 || !strings.Contains(out, "Compared: 1.") {
				t.Errorf("status %d, expected 0 with a comparison\n%s", status, out)
			}
		})
	}
	if state() != before {
		t.Error("the other repository changed")
	}
}
