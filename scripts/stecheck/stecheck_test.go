package stecheck

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRepositoryDocumentsAreSTE is the check of CI: it runs with "go test ./...".
func TestRepositoryDocumentsAreSTE(t *testing.T) {
	problems, files, err := Check("../..")
	if err != nil {
		t.Fatal(err)
	}
	// A check that reads no file also finds no problem.
	for _, name := range []string{"README.md", "SECURITY.md", "CHANGELOG.md", "docs/api.md",
		"docs/development.md", "docs/adr/0001-performance-benchmarks.md"} {
		if !slices.Contains(files, name) {
			t.Errorf("the check did not read %s", name)
		}
	}
	for _, problem := range problems {
		t.Error(problem)
	}
}

// words returns a sentence of n words with a period.
func words(first string, n int) string {
	return first + strings.Repeat(" data", n-1) + "."
}

func TestCheckText(t *testing.T) {
	sentences := func(n int) string { return strings.TrimSpace(strings.Repeat("The host is up. ", n)) }
	for _, test := range []struct {
		name string
		text string
		want []string // a part of each problem, in sequence
	}{
		// Sentence length
		{"description at the limit", words("The", 25), nil},
		{"description over the limit", words("The", 26), []string{"1: a descriptive sentence has 26 words (maximum 25)"}},
		{"numbered step at the limit", "1. " + words("The", 20), nil},
		{"numbered step over the limit", "1. " + words("The", 21), []string{"1: a procedural sentence has 21 words (maximum 20)"}},
		{"imperative at the limit", words("Set", 20), nil},
		{"imperative over the limit", words("Set", 21), []string{"procedural sentence has 21"}},
		{"second sentence is imperative", "The host is up. " + words("Use", 21), []string{"procedural sentence has 21"}},
		{"negative imperative", "- Do not " + words("use", 19), []string{"procedural sentence has 21"}},
		{"caution", "**CAUTION:** " + words("The", 21), []string{"procedural sentence has 21"}},
		{"second sentence of a caution", "**WARNING:** Stop. " + words("The", 21), []string{"procedural sentence has 21"}},
		{"note is a description", "**NOTE:** " + words("The", 25), nil},
		{"sentence over two lines", words("The", 13)[:len(words("The", 13))-1] + "\n" + words("data", 13), []string{"1: a descriptive sentence has 26"}},
		{"list item", "- " + words("The", 26), []string{"descriptive sentence has 26"}},
		{"table cell", "| a |\n|---|\n| " + words("The", 26) + " |", []string{"3: a descriptive sentence has 26"}},
		{"two table cells", "| " + words("The", 14) + " | " + words("The", 14) + " |", nil},

		// Word count
		{"code span is one word", "`a b c d e f g h` " + words("data", 24), nil},
		{"pipe in a code span of a table", "| `a | b` " + words("data", 24) + " |", nil},
		{"quoted text is one word", `"a b c d e f g h" ` + words("data", 24), nil},
		{"number with a unit is one word", "Wait 10 seconds " + words("data", 18), nil},
		{"link target does not count", "[data](a%20b.md) " + words("data", 24), nil},
		{"link with a title of a heading is one word", "# One two three four\n\n[One two three four](x.md) " + words("data", 24), nil},
		{"other link text counts", "[one two] " + words("data", 24), []string{"descriptive sentence has 26"}},
		{"proper noun is one word", "Docker Compose InfluxDB 3 Core " + words("data", 23), nil},
		{"parentheses are one word", "(one two three four) " + words("data", 24), nil},
		{"text in parentheses is a sentence", "The host (" + words("data", 26) + ") is up.", []string{"descriptive sentence has 26"}},
		{"symbols are no words", "× → — " + words("data", 25), nil},

		// Paragraphs
		{"six sentences", sentences(6), nil},
		{"seven sentences", sentences(7), []string{"1: a paragraph has 7 sentences (maximum 6)"}},
		{"two paragraphs", sentences(4) + "\n\n" + sentences(4), nil},
		{"two list items", "- " + sentences(4) + "\n- " + sentences(4), nil},
		{"seven sentences over lines", strings.Repeat("The host is up.\n", 7), []string{"paragraph has 7"}},
		{"a table cell is no paragraph", "| " + sentences(7) + " |", nil},

		// Contractions and punctuation
		{"don't", "You don't see it.", []string{`contraction "don't"`}},
		{"it's with a typographic apostrophe", "It’s up.", []string{"contraction"}},
		{"you'll", "Then you'll see it.", []string{"contraction"}},
		{"possessive", "The host's alias is empty.", nil},
		{"Let's Encrypt", "Let's Encrypt gives certificates.", nil},
		{"semicolon", "The host is up; the probe is done.", []string{"semicolon"}},

		// Words
		{"not approved", "This allows a probe.", []string{`"allows" is not approved (use LET)`}},
		{"capital letter", "However, the host is up.", []string{`"however"`}},
		{"two words", "Stop it prior to the update.", []string{`"prior to"`}},
		{"part of a word", "The oldfile and the shoulder are here.", nil},
		{"whole number is a technical noun", "The value is a whole number.", nil},
		{"whole", "The whole file is here.", []string{`"whole"`}},
		{"May is a month", "It is May.", nil},
		{"real-time is a technical noun", "The real-time events are here.", nil},
		{"true in code", "The value is `true`.", nil},
		{"true", "This is true.", []string{`"true"`}},
		{"may", "It may stop.", []string{`"may"`}},
		{"Latin abbreviation", "Use a tool, e.g. curl.", []string{`"e.g"`}},
		{"in a heading", "## How to utilize DINIS", []string{`"utilize"`}},
		{"in a table", "| We ensure it. |", []string{`"ensure"`}},
		{"-ing form", "The host is starting.", []string{`"-ing" form "starting"`}},
		{"not approved word with -ing", "It brings data.", []string{`"brings" is not approved`}},
		{"technical noun with -ing", "The settings and the warnings of a ping.", nil},
		{"-ing in a heading", "## Logging", nil},
		{"present perfect", "DINIS has stopped the probe.", []string{`perfect tense "has stopped"`}},
		{"perfect with not", "The files have not been changed.", []string{"perfect tense"}},
		{"have is a main verb", "The hosts have a history.", nil},
		{"passive with an agent", "The file is written by DINIS.", []string{`passive voice "is written by"`}},
		{"participle as an adjective", "The port is closed.", nil},

		// Text that the check does not read
		{"fenced code", "```text\nWe don't utilize it; " + words("data", 30) + "\n```", nil},
		{"indented fence", "1. Do it:\n\n   ~~~\n   don't;\n   ~~~", nil},
		{"code span", "The value `don't; utilize` is here.", nil},
		{"code span over two lines", "The value `a\nutilize` is here.", nil},
		{"quoted text", `The message is "could not utilize".`, nil},
		{"HTML comment", "<!-- don't\nutilize -->", nil},
		{"link target", "[the manual](utilize.md#dont)", nil},
		{"line after a code block", "```\ncode\n```\nWe utilize it.", []string{`4: "utilize"`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := checkText("x.md", test.text, titlesOf(test.text))
			if len(got) != len(test.want) {
				t.Fatalf("got %d problems %q, want %d", len(got), got, len(test.want))
			}
			for i := range got {
				if !strings.Contains(got[i], test.want[i]) {
					t.Errorf("problem %q does not have %q", got[i], test.want[i])
				}
			}
		})
	}
}

func TestChangelogWithoutReleases(t *testing.T) {
	text := "# Changelog\n\nWe utilize it.\n\n## Unreleased\n\n### Added\n\nWe utilize it.\n\n## 1.0.0\n\nWe utilize it.\n"
	got := checkText("CHANGELOG.md", unreleased(text), nil)
	// The text before the first version, and the section "Unreleased".
	if len(got) != 2 || !strings.HasPrefix(got[0], "CHANGELOG.md:3: ") || !strings.HasPrefix(got[1], "CHANGELOG.md:9: ") {
		t.Errorf("got %q, want problems in the lines 3 and 9", got)
	}
	// After a release, there is no such section: released text stays as it is.
	if got := checkText("CHANGELOG.md", unreleased("## 1.0.0\n\nWe utilize it.\n"), nil); len(got) != 0 {
		t.Errorf("got %q, want no problem", got)
	}
}

func TestCheckReadsTheFiles(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"README.md":        "# One two three four five six\n",
		"docs/sub/a.MD":    "We utilize it.\n\n[One two three four five six](../../README.md) " + words("data", 24) + "\n",
		".github/b.md":     "We utilize it.\n",
		".cache/c.md":      "We utilize it.\n",
		"notes.txt":        "We utilize it.\n",
		"CHANGELOG.md":     "## 1.0.0\n\nWe utilize it.\n",
		"docs/other/d.md":  "The host is up.\n",
		"docs/other/.e.go": "package e\n",
		// Packages of the dashboard tests: their texts are not texts of DINIS
		"test/ui/node_modules/p/README.md": "We utilize it.\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	problems, files, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []string{".github/b.md", "CHANGELOG.md", "README.md", "docs/other/d.md", "docs/sub/a.MD"}
	if !slices.Equal(files, wantFiles) {
		t.Errorf("files %q, want %q", files, wantFiles)
	}
	want := []string{`.github/b.md:1: "utilize" is not approved (use USE)`, `docs/sub/a.MD:1: "utilize" is not approved (use USE)`}
	if !slices.Equal(problems, want) {
		t.Errorf("problems %q, want %q", problems, want)
	}
	if _, _, err := Check(filepath.Join(root, "none")); err == nil {
		t.Error("no error for a directory that is not there")
	}
}
