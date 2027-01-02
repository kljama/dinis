// Package doccheck finds broken links in the Markdown files of the repository. Its test
// TestRepositoryLinks runs with "go test ./...", and so it runs in CI.
//
// It checks the relative links: the target file or directory must be in the repository, and
// an anchor (#name) of a link to a Markdown file must be a heading of that file. It does not
// check links with a scheme (https:, mailto:), and it does not use the network.
//
// Its limits: it knows the links "[text](target)" and "[name]: target", and the headings
// that start with "#". It does not know HTML tags (<a href>, <a name>) and headings with a
// line of "=" or "-" below them: a link to such a heading is an error.
package doccheck

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	// The target of "[text](target)" and "![text](target "title")". The target is the part
	// after "](", so a text with brackets in it is no problem. A target in <...> can have
	// spaces (the first group), each other target cannot (the second group). A title is in
	// double quotes, single quotes or brackets.
	inlineLink = regexp.MustCompile(`\]\(\s*(?:<([^<>]*)>|([^()<>\s]*(?:\([^()<>\s]*\)[^()<>\s]*)*))(?:\s+(?:"[^"]*"|'[^']*'|\([^()]*\)))?\s*\)`)
	// A reference definition: "[name]: target", with the same two groups
	referenceLink = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s+(?:<([^<>]*)>|([^<>\s]+))`)
	scheme        = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	heading       = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s+(.*?))?(?:\s+#+)?\s*$`)
	headingLink   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
)

// markdown is what the check needs from one file.
type markdown struct {
	anchors map[string]bool
	links   []link
}

type link struct {
	line   int
	target string
}

// parse reads the headings and the links of a Markdown text. A fenced code block has
// neither, and a code span has no link.
func parse(text string) markdown {
	md := markdown{anchors: map[string]bool{}}
	fence := "" // the characters that opened the current code block
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			// The block ends with at least as many of the same character, and nothing else
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if f := openingFence(trimmed); f != "" {
			fence = f
			continue
		}
		if m := heading.FindStringSubmatch(line); m != nil {
			md.addAnchor(slug(m[1]))
		}
		plain := withoutCodeSpans(line)
		for _, m := range inlineLink.FindAllStringSubmatch(plain, -1) {
			md.links = append(md.links, link{line: i + 1, target: m[1] + m[2]})
		}
		if m := referenceLink.FindStringSubmatch(plain); m != nil {
			md.links = append(md.links, link{line: i + 1, target: m[1] + m[2]})
		}
	}
	return md
}

// openingFence returns the backticks or tildes that open a code block, or "".
func openingFence(line string) string {
	for _, c := range []string{"`", "~"} {
		n := len(line) - len(strings.TrimLeft(line, c))
		// A backtick after three backticks: a code span in a line, not a code block
		if n >= 3 && (c != "`" || !strings.Contains(line[n:], c)) {
			return line[:n]
		}
	}
	return ""
}

// withoutCodeSpans removes the text between a run of backticks and the next run of the same
// length. A run with no partner is normal text.
func withoutCodeSpans(line string) string {
	var out strings.Builder
	for {
		start := strings.IndexByte(line, '`')
		if start < 0 {
			break
		}
		n := backticks(line[start:])
		rest := line[start+n:]
		end := -1
		for i := 0; i < len(rest); {
			if rest[i] != '`' {
				i++
				continue
			}
			m := backticks(rest[i:])
			if m == n {
				end = i + m
				break
			}
			i += m
		}
		if end < 0 {
			out.WriteString(line[:start+n])
			line = rest
			continue
		}
		out.WriteString(line[:start])
		line = rest[end:]
	}
	out.WriteString(line)
	return out.String()
}

func backticks(s string) int {
	return len(s) - len(strings.TrimLeft(s, "`"))
}

// slug returns the anchor that GitHub gives a heading: the text in lower case, without
// punctuation, with a hyphen for each space.
func slug(title string) string {
	title = headingLink.ReplaceAllString(title, "$1")
	var out strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case r == ' ':
			out.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			out.WriteRune(r)
		}
	}
	return out.String()
}

// addAnchor adds the anchor of a heading. For a second heading with the same text, GitHub
// adds "-1" to the anchor, for a third one "-2".
func (md *markdown) addAnchor(anchor string) {
	unique := anchor
	for n := 1; md.anchors[unique]; n++ {
		unique = fmt.Sprintf("%s-%d", anchor, n)
	}
	md.anchors[unique] = true
}

// Check reads all Markdown files below root, and returns one text for each broken link and
// the number of the relative links. It does not read hidden directories, except .github, and
// it does not read node_modules (packages of the dashboard tests).
func Check(root string) (problems []string, links int, err error) {
	files := map[string]markdown{} // by the path below root, with "/"
	err = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name != root && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") && d.Name() != ".github") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(name), ".md") {
			return nil
		}
		text, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = parse(string(text))
		return nil
	})
	if err != nil {
		return nil, 0, err
	}

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, l := range files[name].links {
			if scheme.MatchString(l.target) || strings.HasPrefix(l.target, "//") {
				continue
			}
			links++
			if problem := checkLink(root, files, name, l.target); problem != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: link %q: %s", name, l.line, l.target, problem))
			}
		}
	}
	return problems, links, nil
}

// checkLink returns what is wrong with a relative link of the file from, or "".
func checkLink(root string, files map[string]markdown, from, target string) string {
	file, anchor, hasAnchor := strings.Cut(target, "#")
	file, _, _ = strings.Cut(file, "?")
	file, err := url.PathUnescape(file)
	if err != nil {
		return "it has a wrong percent code"
	}
	switch {
	case file == "":
		if !hasAnchor {
			return "it is empty"
		}
		file = from
	case strings.HasPrefix(file, "/"):
		file = path.Clean(strings.TrimLeft(file, "/")) // GitHub: from the root of the repository
	default:
		file = path.Join(path.Dir(from), file)
	}
	if file == ".." || strings.HasPrefix(file, "../") {
		return "it leaves the repository"
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(file))); err != nil {
		return "there is no file " + file
	}
	md, isMarkdown := files[file]
	if !hasAnchor || !isMarkdown {
		return ""
	}
	anchor, err = url.PathUnescape(anchor)
	if err != nil {
		return "it has a wrong percent code"
	}
	if !md.anchors[anchor] {
		return "there is no heading with the anchor #" + anchor + " in " + file
	}
	return ""
}
