package doccheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRepositoryLinks is the check of CI: each relative link of each Markdown file of the
// repository has a target.
func TestRepositoryLinks(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("%s is not the root of the repository: %v", root, err)
	}
	problems, links, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
	// A check that finds no link checks nothing
	if links == 0 {
		t.Error("the check found no relative link")
	}
}

// repository makes a directory with the files, by their path with "/".
func repository(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The packages of the dashboard tests are in node_modules. Their texts are not texts of DINIS.
func TestCheckDoesNotReadNodeModules(t *testing.T) {
	root := repository(t, map[string]string{
		"README.md":                        "# Title\n",
		"test/ui/node_modules/p/README.md": "[a](missing.md)\n",
	})
	problems, links, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 || links != 0 {
		t.Errorf("problems %q and %d links, want no problem and no link", problems, links)
	}
}

// other is the target file of the tests of TestCheck.
const other = "# Other file\n\n## Two words\n\n## `code` and _admin, InfluxDB 3: a (test)?\n\n" +
	"## Twice\n\n## Twice\n\n## A [linked](https://example.com) title ##\n\n" +
	"### Third level\n\n###### Sixth level\n\n## Über Größe\n\n## Cafe\u0301 au lait\n\n" +
	"```bash\n# not a heading\n```\n\n~~~~\n~~~\n# also not a heading\n~~~~\n\n## After the blocks\n"

func TestCheck(t *testing.T) {
	tests := []struct {
		name  string
		line  string // a line of README.md
		links int    // the relative links in the line
		want  string // "" for no problem, or a part of the problem
	}{
		{"file", "[a](docs/other.md)", 1, ""},
		{"no file", "[a](docs/missing.md)", 1, "there is no file docs/missing.md"},
		{"a file name has its case", "[a](docs/Other.md)", 1, "there is no file"},
		{"directory", "[a](docs/)", 1, ""},
		{"other file type", "[a](main.go)", 1, ""},
		{"a line of a code file", "[a](main.go#L1)", 1, ""},
		{"anchor", "[a](docs/other.md#two-words)", 1, ""},
		{"no anchor", "[a](docs/other.md#three-words)", 1, "there is no heading with the anchor #three-words in docs/other.md"},
		{"an anchor has lower case", "[a](docs/other.md#Two-words)", 1, "no heading"},
		{"punctuation", "[a](docs/other.md#code-and-_admin-influxdb-3-a-test)", 1, ""},
		{"first of two headings", "[a](docs/other.md#twice)", 1, ""},
		{"second of two headings", "[a](docs/other.md#twice-1)", 1, ""},
		{"no third heading", "[a](docs/other.md#twice-2)", 1, "no heading"},
		{"link in a heading", "[a](docs/other.md#a-linked-title)", 1, ""},
		{"comment in a code block", "[a](docs/other.md#not-a-heading)", 1, "no heading"},
		{"block with a longer fence", "[a](docs/other.md#also-not-a-heading)", 1, "no heading"},
		{"heading after the blocks", "[a](docs/other.md#after-the-blocks)", 1, ""},
		{"anchor in the same file", "[a](#readme)", 1, ""},
		{"no anchor in the same file", "[a](#two-words)", 1, "no heading"},
		{"empty link", "[a]()", 1, "it is empty"},
		{"from the root", "[a](/docs/other.md)", 1, ""},
		{"out of the repository", "[a](../other.md)", 1, "it leaves the repository"},
		{"title", `[a](docs/missing.md "Title")`, 1, "there is no file"},
		{"angle brackets", "[a](<docs/missing.md>)", 1, "there is no file"},
		{"image", "![a](docs/missing.png)", 1, "there is no file"},
		{"percent code", "[a](docs/with%20space.md)", 1, ""},
		{"brackets in the target", "[a](docs/x(1).md)", 1, ""},
		{"brackets in the text", "[the `a[1]` and [b]](docs/missing.md)", 1, "there is no file"},
		{"two links", "[a](docs/other.md) and [b](docs/missing.md)", 2, "there is no file docs/missing.md"},
		{"reference", "[name]: docs/missing.md", 1, "there is no file"},
		{"web address", "[a](https://example.com/missing.md#x)", 0, ""},
		{"mail", "[a](mailto:a@example.com)", 0, ""},
		{"code span", "`[a](docs/missing.md)`", 0, ""},
		{"code span with two backticks", "``a ` [a](docs/missing.md)``", 0, ""},
		{"backtick with no partner", "` [a](docs/missing.md)", 1, "there is no file"},
		{"code block", "```\n[a](docs/missing.md)\n```", 0, ""},
		{"a line with text does not close a block", "```\n```text\n[a](docs/missing.md)\n```", 0, ""},
		{"code block in a list", "-   item\n\n    ```text\n    [a](docs/missing.md)\n    ```", 0, ""},
		{"link after a code block", "```\ncode\n```\n[a](docs/missing.md)", 1, "there is no file"},
		{"hidden directory .github", "[a](.github/notes.md)", 1, ""},
		{"title in single quotes", "[a](docs/missing.md 'Title')", 1, "there is no file docs/missing.md"},
		{"title in brackets", "[a](docs/missing.md (Title))", 1, "there is no file docs/missing.md"},
		{"space in angle brackets", "[a](<docs/missing file.md>)", 1, "there is no file docs/missing file.md"},
		{"file with a space in angle brackets", "[a](<docs/with space.md>)", 1, ""},
		{"empty angle brackets", "[a](<>)", 1, "it is empty"},
		{"reference with a space", "[name]: <docs/missing file.md>", 1, "there is no file docs/missing file.md"},
		{"link after three backticks in a line", "```a``` [a](docs/missing.md)", 1, "there is no file"},
		{"line after three backticks in a line", "```a``` is code.\n[a](docs/missing.md)", 1, "there is no file"},
		{"tilde block with a backtick after the fence", "~~~ `x`\n[a](docs/missing.md)\n~~~", 0, ""},
		{"heading of level 3", "[a](docs/other.md#third-level)", 1, ""},
		{"heading of level 6", "[a](docs/other.md#sixth-level)", 1, ""},
		{"letters that are not ASCII", "[a](docs/other.md#über-größe)", 1, ""},
		{"combining mark", "[a](docs/other.md#cafe\u0301-au-lait)", 1, ""},
		{"percent code in an anchor", "[a](docs/other.md#%C3%BCber-gr%C3%B6%C3%9Fe)", 1, ""},
		{"query", "[a](docs/other.md?plain=1)", 1, ""},
		{"query and anchor", "[a](docs/other.md?plain=1#two-words)", 1, ""},
		{"address with no scheme", "[a](//example.com/missing.md)", 0, ""},
		{"only two dots", "[a](..)", 1, "it leaves the repository"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := repository(t, map[string]string{
				"README.md":          "# README\n\n" + test.line + "\n",
				"main.go":            "package main\n",
				"docs/other.md":      other,
				"docs/with space.md": "# x\n",
				"docs/x(1).md":       "# x\n",
				".github/notes.md":   "# x\n",
				".cache/broken.md":   "[a](missing.md)\n", // not a part of the repository
			})
			problems, links, err := Check(root)
			if err != nil {
				t.Fatal(err)
			}
			if links != test.links {
				t.Errorf("%d relative links, want %d", links, test.links)
			}
			switch {
			case test.want == "" && len(problems) != 0:
				t.Errorf("problems %q, want none", problems)
			case test.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], test.want)):
				t.Errorf("problems %q, want one with %q", problems, test.want)
			}
		})
	}
}

// A problem names the file and the line of the link, also in a file of a directory, and a
// link of such a file starts in that directory.
func TestCheckProblemText(t *testing.T) {
	root := repository(t, map[string]string{
		"README.md":      "# README\n",
		"docs/a.md":      "# A\n\n[up](../README.md#readme)\n[side](b.md)\n[bad](../README.md#none)\n",
		"docs/b.md":      "# B\n\n[from the root](/README.md#readme)\n",
		".github/x.md":   "[bad](missing.md)\n",
		"docs/sub/c.MD":  "[bad](../missing.md)\n",
		"docs/notes.txt": "[bad](missing.md)\n",
	})
	problems, links, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`.github/x.md:1: link "missing.md": there is no file .github/missing.md`,
		`docs/a.md:5: link "../README.md#none": there is no heading with the anchor #none in README.md`,
		`docs/sub/c.MD:1: link "../missing.md": there is no file docs/missing.md`,
	}
	if strings.Join(problems, "\n") != strings.Join(want, "\n") {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(problems, "\n"), strings.Join(want, "\n"))
	}
	if links != 6 {
		t.Errorf("%d relative links, want 6", links)
	}
}
