// Package stecheck checks the Markdown files of the repository for some rules of ASD-STE100
// Simplified Technical English (Issue 9, January 2025). Its test
// TestRepositoryDocumentsAreSTE runs with "go test ./...", and so it runs in CI.
//
// It is not a full check of STE: docs/development.md has the list of the rules that it
// checks and of the rules that a person must check. It reads all Markdown files, but not the
// sections of the released versions in CHANGELOG.md. It does not read code blocks, code spans,
// HTML comments, link targets and quoted text.
package stecheck

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// The limits of the rules 5.1, 6.3 and 6.6.
const (
	maxProcedureWords   = 20
	maxDescriptionWords = 25
	maxSentences        = 6
)

// notApproved has words that the dictionary of Issue 9 gives as "not approved", with the
// approved alternative of the dictionary. A key can have more forms of one word. Add a word
// only after you find its entry in the dictionary. Do not add a word that can also be
// correct (an approved meaning, a technical noun or a technical verb of this project).
var notApproved = map[string]string{
	"ability": "CAN", "additional": "MORE", "allow allows allowed allowing": "LET",
	"amount": "QUANTITY", "already": "IN PROGRESS", "another": "ONE, MORE or DIFFERENT",
	"appear appears appeared": "SHOW", "arrive arrives arrived": "GET", "bring brings": "MOVE or PUT", "assist assists": "HELP",
	"attempt attempts attempted": "TRY", "avoid avoids avoided": "PREVENT",
	"begin begins began": "START", "big": "LARGE", "both": "THE TWO", "capable": "CAN",
	"cease ceases": "STOP", "comparison comparisons": "COMPARE (a verb)", "checked checking": "MAKE SURE, MEASURE, EXAMINE or CHECK (a noun)", "choose chooses chose chosen": "SELECT",
	"commence commences": "START", "covers covered": "INCLUDE or HAVE", "detail details": "INSTRUCTION, or write \"information\"",
	"decide decides decided": "SELECT or DECISION", "determine determines determined": "FIND",
	"displayed": "SHOW", "either": "ONE or OR", "enough": "SUFFICIENT", "ensure ensures ensured": "MAKE SURE",
	"every": "ALL or EACH", "exceed exceeds exceeded": "MORE THAN", "fail fails": "FAILURE (a noun)",
	"failed": "DEFECTIVE or UNSERVICEABLE", "few": "SOME", "following": "THESE or FOLLOW", "gap gaps": "CLEARANCE, DISTANCE or SPACE",
	"however": "BUT", "indicate indicates indicated": "SHOW", "initiate initiates": "START",
	"instead": "\"and not\" for a replacement, ALTERNATIVE (a noun) only for a choice", "insufficient": "NOT SUFFICIENT", "later": "THEN or SUBSEQUENT",
	"maintain maintains maintained": "KEEP", "may": "CAN", "modify modifies modified": "CHANGE",
	"need needs needed": "NECESSARY", "never": "DO NOT", "notify notifies": "TELL",
	"observe observes": "MONITOR, SEE or OBEY", "obtain obtains obtained": "GET",
	"old older oldest": "REMAINING, USED or EXPIRED, or say which version it is", "once": "ONE or WHEN", "per": "FOR EACH",
	"perform performs performed": "DO", "permit permits": "LET",
	"prohibit prohibits": "PREVENT", "provide provides provided": "GIVE or SUPPLY",
	"reach reaches reached": "GET or TOUCH", "reduce reduces reduced": "DECREASE",
	"remain remains remained": "STAY", "require requires required": "NECESSARY",
	"retain retains": "KEEP", "several": "SOME",
	"shall": "MUST", "should": "MUST or IF", "specific": "SPECIFIED", "still": "STAY or CONTINUE",
	"stored": "KEEP or CONTAIN", "terminate terminates": "STOP", "tested": "TEST (a noun)",
	"therefore": "THUS", "upon": "ON or WHEN", "utilize utilizes utilized": "USE", "various": "DIFFERENT",
	"verify verifies verified": "MAKE SURE", "via": "THROUGH", "whether": "IF", "whilst": "WHILE",
	"whole": "FULL or ALL", "within": "IN", "works worked": "WORK (a noun)",
	"would": "CAN", "yet": "BUT or AT THIS TIME",
	"any": "ONE, or no word", "case cases": "CONDITION or IF", "confirm confirms": "MAKE SURE",
	"delay delays": "INTERVAL or AFTER", "exist exists": "BE", "false": "INCORRECT",
	"happen happens happened": "OCCUR", "just": "IMMEDIATELY", "lose loses": "DECREASE",
	"noisy": "NOISE (a noun)", "omit omits": "DO NOT or IGNORE", "option options": "ALTERNATIVE",
	"real": "AGREE", "successful": "CORRECT or SATISFACTORY", "true": "CORRECT or AGREE",
	"valid": "CORRECT or APPLICABLE", "wrong": "INCORRECT",
	// The general recommendations GR-6 (Latin abbreviations) and GR-7 (gender-specific pronouns)
	"e.g": "for example", "i.e": "that is", "etc": "a full list",
	"he she him her his hers": "a neutral term",
}

// phrases are entries of more than one word: "prior to", and "increase", which is approved
// only as a verb.
var phrases = map[string]string{
	"prior to": "BEFORE", "an increase": "INCREASE (a verb)", "the increase": "INCREASE (a verb)",
}

// verbOnly has words that the dictionary does not approve as a verb. The same word can be a
// correct noun, so the check looks for the signs of a verb (verbUses).
var verbOnly = map[string]string{
	"work": "WORK (a noun)", "test tests": "TEST (a noun)", "end ends ended": "STOP or COMPLETE",
	"restart restarts restarted": "START",
}

// technicalTerms have a word of notApproved in a correct use.
var technicalTerms = []string{"whole number", "whole numbers"}

// ingWords are the words with "ing" at the end that a text can have: the approved words
// (rule 3.5) and the technical nouns of this project (docs/development.md).
var ingWords = wordSet("during lighting mating missing opening remaining routing servicing something " +
	"alerting breaking heading headings monitoring operating ping pings rebinding setting settings string strings " +
	"tracking warning warnings")

// imperatives start a procedural sentence. The list has no word that frequently starts a
// description (for example "Open" or "Start", which are also an adjective and a noun).
var imperatives = wordSet("accept add build calculate change click close compare connect continue " +
	"copy correct delete disable disconnect do download edit enable enter examine find get give " +
	"import install keep load look make measure monitor open press push put read refer remove " +
	"rename replace run save select send set show start stop type update upgrade use wait write")

// properNouns count as one word (rule 8.6), longest first.
var properNouns = []string{
	"ASD-STE100 Simplified Technical English", "Simplified Technical English",
	"InfluxDB 3 Explorer", "InfluxDB 3 Core", "InfluxDB 3", "Docker Compose",
	"Destination Unreachable", "Time Exceeded",
	"Server-Sent Events", "Let's Encrypt", "Mann-Whitney U", "MIT License",
}

var (
	heading      = regexp.MustCompile(`^ {0,3}#{1,6}\s+(.*?)(?:\s+#+)?\s*$`)
	listItem     = regexp.MustCompile(`^\s*([-*+]|\d{1,3}[.)])\s+(.*)$`)
	tableDivider = regexp.MustCompile(`^\s*\|?[\s:|-]+\|[\s:|-]*$`)
	comment      = regexp.MustCompile(`(?s)<!--.*?-->`)
	autolink     = regexp.MustCompile(`<[a-z]+://[^>\s]*>`)
	// "[text](target)", and one level of brackets in the text and in the target
	link = regexp.MustCompile(`!?\[((?:[^\[\]]|\[[^\[\]]*\])*)\]\((?:[^()]|\([^()]*\))*\)`)
	// A quote mark opens a quoted text only before a word, and closes it only after one: a
	// quote mark with no partner hides no text.
	quoted = regexp.MustCompile(`(^|[\s(\[:/])(?:"(?:[^"\s](?:[^"]*[^"\s])?)"|“[^“”]*”)($|[\s.,:;!?)\]/])`)
	// Underscores for italics at the start or the end of a word. Asterisks go always.
	underscores = regexp.MustCompile(`(^|[\s("])_+|_+($|[\s.,:;!?)"])`)
	quotePrefix = regexp.MustCompile(`^ {0,3}(?:> ?)+`)
	// A number, also with a unit, is one word (rule 8.6).
	measure     = regexp.MustCompile(`\d[\d.,]*\s*(?:%|°C|(?:ms|seconds?|minutes?|hours?|days?|bytes?|KB|MB|GB|KiB|MiB)\b)`)
	parentheses = regexp.MustCompile(`(^|\s)\(([^()]*)\)`)
	sentenceEnd = regexp.MustCompile(`[.!?]+(?:\s+|$)`)
	safetyLabel = regexp.MustCompile(`^(?:CAUTION|WARNING):\s*`)
	noteLabel   = regexp.MustCompile(`^NOTES?:\s*`)
	contraction = regexp.MustCompile(`(?i)\b[a-z]+n['’]t\b|\b[a-z]+['’](?:re|ve|ll|m|d)\b|\b(?:it|that|there|here|what|who|let|he|she)['’]s\b`)
	perfect     = regexp.MustCompile(`(?i)\b(?:has|have|had)\s+(?:(?:not|also|already|never|always|only|just|still|since|yet|now)\s+){0,3}` +
		`(\w+ed|become|been|begun|broken|brought|built|chosen|come|done|drawn|driven|fallen|felt|found|frozen|given|gone|got|gotten|grown|held|hidden|kept|known|left|lost|made|meant|met|paid|put|read|risen|run|said|seen|sent|set|shown|spent|stood|stuck|taken|thought|told|understood|won|written)(?:$|[^\w-])`)
	passiveWithBy = regexp.MustCompile(`(?i)\b(?:is|are|was|were|be|been)\s+(?:not\s+)?(?:\w+ed|made|sent|found|given|taken|written|read|kept|shown|done|set|held|built)\s+by\b`)
	// A word with hyphens is one word (rule 8.7): "case-sensitive" is not "case".
	wordPattern = regexp.MustCompile(`[A-Za-z]+(?:[.-][A-Za-z]+)*`)
	// The first word of an instruction can come after a condition (rule 5.4).
	condition = regexp.MustCompile(`^(?:If|When|Before|After|While|Until|Unless|To|For|With|Without|In|On|At)\b`)
)

func wordSet(list string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(list) {
		set[word] = true
	}
	return set
}

// verbUses find a word of verbOnly that is a verb: after "to", a modal verb or a pronoun,
// before an article at the start of a sentence or after "and", and the "-s" form before a
// preposition. A person must find the other uses.
var verbUses = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:to|not|can|cannot|must|will|does|do|you|we|they)\s+(work|test|end|restart)\b`),
	regexp.MustCompile(`(?i)\b(?:it|that|which|DINIS)\s+(works|tests|ends|restarts)\b`),
	regexp.MustCompile(`(?:^|[.!?]\s+|\b(?:and|then)\s+|\bThen\s+)(?i:(work|test|end|restart))\s+(?:the|a|an|this|these|your|each|all|it|DINIS)\b`),
	regexp.MustCompile(`(?i)\b(ends)\s+(?:with|at|when|after|before|on|in)\b`),
	regexp.MustCompile(`(?i)\b(ended|restarted)\b`),
}

// verbWords has one entry for each form of verbOnly.
var verbWords = forms(verbOnly)

// badWords has one entry for each form of notApproved.
var badWords = forms(notApproved)

func forms(list map[string]string) map[string]string {
	words := map[string]string{}
	for keys, alternative := range list {
		for _, form := range strings.Fields(keys) {
			words[form] = alternative
		}
	}
	return words
}

// Check reads all Markdown files below root. It returns one text for each problem, and the
// files that it read. It does not read hidden directories, except .github, and it does not
// read node_modules (packages of the dashboard tests).
func Check(root string) (problems, files []string, err error) {
	texts := map[string]string{} // by the path below root, with "/"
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
		rel = filepath.ToSlash(rel)
		texts[rel] = string(text)
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	slices.Sort(files)
	titles := map[string]bool{}
	for _, text := range texts {
		for title := range titlesOf(text) {
			titles[title] = true
		}
	}
	for _, name := range files {
		text := texts[name]
		if name == "CHANGELOG.md" {
			text = unreleased(text)
		}
		problems = append(problems, checkText(name, text, titles)...)
	}
	return problems, files, nil
}

// unreleased drops the released versions of the changelog. It keeps the text before the first
// version, the section "## Unreleased", and the line numbers: each other line becomes empty.
func unreleased(text string) string {
	lines := strings.Split(text, "\n")
	inside := true
	for i, line := range lines {
		if strings.HasPrefix(line, "## ") {
			inside = strings.TrimSpace(line) == "## Unreleased"
		}
		if !inside {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// titlesOf returns the headings of a text, as the text of a link to them has them.
func titlesOf(text string) map[string]bool {
	titles := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if m := heading.FindStringSubmatch(line); m != nil {
			titles[strings.ReplaceAll(m[1], "`", "")] = true
		}
	}
	return titles
}

type kind int

const (
	paragraph kind = iota
	step           // an item of a numbered list
	bullet
	title
	cell // of a table
)

// block is a part of a text that has sentences: a paragraph, a list item, a heading or a
// cell of a table.
type block struct {
	line int
	kind kind
	text string
}

// blocks divides a Markdown text. It drops the code blocks.
func blocks(text string) []block {
	// A comment keeps its line breaks, so the line numbers stay correct.
	text = comment.ReplaceAllStringFunc(text, func(c string) string {
		return strings.Repeat("\n", strings.Count(c, "\n"))
	})
	var all []block
	var open *block
	end := func() {
		if open != nil {
			all = append(all, *open)
			open = nil
		}
	}
	fence := ""
	var items []item // the list items that are open, the outer one first
	blank, code := true, false
	for i, line := range strings.Split(text, "\n") {
		line = quotePrefix.ReplaceAllString(line, "")
		line = strings.ReplaceAll(line, "\t", "    ")
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if trimmed == "" {
			end()
			blank = true
			continue
		}
		isItem, isHeading, f := listItem.MatchString(line), heading.MatchString(line), openingFence(trimmed)
		// A line with less indent ends a list item. Without an empty line before it, a
		// line of text continues the item.
		if blank || isItem || isHeading || f != "" {
			for len(items) > 0 && indent < items[len(items)-1].indent {
				items = items[:len(items)-1]
			}
		}
		// 4 spaces more than the text around it make a code block, after an empty line.
		base := 0
		if len(items) > 0 {
			base = items[len(items)-1].indent
		}
		if (blank || code) && indent >= base+4 {
			code = true
			continue
		}
		blank, code = false, false
		if f != "" {
			end()
			fence = f
			continue
		}
		// Each part of a numbered step is a part of a procedure.
		inStep := slices.ContainsFunc(items, func(it item) bool { return it.step })
		switch {
		case isHeading:
			end()
			all = append(all, block{i + 1, title, heading.FindStringSubmatch(line)[1]})
		case strings.HasPrefix(trimmed, "|"):
			end()
			if !tableDivider.MatchString(trimmed) {
				for _, c := range cells(trimmed) {
					all = append(all, block{i + 1, cell, c})
				}
			}
		case isItem:
			end()
			m := listItem.FindStringSubmatch(line)
			it := item{len(line) - len(m[2]), unicode.IsDigit(rune(m[1][0]))}
			k := bullet
			if it.step || inStep {
				k = step
			}
			items = append(items, it)
			open = &block{i + 1, k, m[2]}
		case open != nil:
			open.text += " " + trimmed
		default:
			k := paragraph
			if inStep {
				k = step
			}
			open = &block{i + 1, k, trimmed}
		}
	}
	end()
	return all
}

// item is an open list item: the column of its text, and if it is a numbered step.
type item struct {
	indent int
	step   bool
}

// openingFence returns the backticks or tildes that open a code block, or "".
func openingFence(line string) string {
	for _, c := range []string{"`", "~"} {
		n := len(line) - len(strings.TrimLeft(line, c))
		if n >= 3 && (c != "`" || !strings.Contains(line[n:], c)) {
			return line[:n]
		}
	}
	return ""
}

// cells divides a row of a table. A "|" in a code span or after "\" divides nothing.
func cells(row string) []string {
	var all []string
	var current strings.Builder
	code := false
	for i := 0; i < len(row); i++ {
		switch {
		case row[i] == '`':
			code = !code
		case row[i] == '\\' && i+1 < len(row):
			current.WriteByte(row[i])
			i++
		case row[i] == '|' && !code:
			if s := strings.TrimSpace(current.String()); s != "" {
				all = append(all, s)
			}
			current.Reset()
			continue
		}
		current.WriteByte(row[i])
	}
	if s := strings.TrimSpace(current.String()); s != "" {
		all = append(all, s)
	}
	return all
}

// mask replaces each part of a block that counts as one word (rules 8.5 and 8.6) with a
// word in capital letters, which no check of words finds. It returns the text, and the
// texts in parentheses: each one is a sentence of its own.
func mask(text string, titles map[string]bool) (string, []string) {
	text = maskCodeSpans(text)
	text = autolink.ReplaceAllString(text, "ADDRESS")
	text = link.ReplaceAllStringFunc(text, func(l string) string {
		label := link.FindStringSubmatch(l)[1]
		// A title of a heading of the manuals is one word. The headings can have code
		// spans, which are masked here.
		if titles[label] {
			return "TITLE"
		}
		return label
	})
	text = strings.ReplaceAll(text, "*", "")
	text = underscores.ReplaceAllString(text, "${1}${2}")
	for _, name := range properNouns {
		text = strings.ReplaceAll(text, name, "NAME")
	}
	// Two passes: two quoted texts can have one space between them.
	for range 2 {
		text = quoted.ReplaceAllString(text, "${1}QUOTE${2}")
	}
	text = measure.ReplaceAllString(text, "NUMBER")
	var inner []string
	for parentheses.MatchString(text) {
		for _, m := range parentheses.FindAllStringSubmatch(text, -1) {
			inner = append(inner, m[2])
		}
		text = parentheses.ReplaceAllString(text, "${1}PARENTHESES")
	}
	return text, inner
}

// maskCodeSpans replaces the text between a run of backticks and the next run of the same
// length. A run with no partner is normal text.
func maskCodeSpans(text string) string {
	var out strings.Builder
	for {
		start := strings.IndexByte(text, '`')
		if start < 0 {
			break
		}
		n := backticks(text[start:])
		rest := text[start+n:]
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
			out.WriteString(text[:start+n])
			text = rest
			continue
		}
		out.WriteString(text[:start])
		out.WriteString("CODE")
		text = rest[end:]
	}
	out.WriteString(text)
	return out.String()
}

func backticks(s string) int {
	return len(s) - len(strings.TrimLeft(s, "`"))
}

func sentences(text string) []string {
	var all []string
	for _, s := range sentenceEnd.Split(text, -1) {
		if countWords(s) > 0 {
			all = append(all, strings.TrimSpace(s))
		}
	}
	return all
}

// countWords counts the parts with a letter or a digit: "→" and "—" are no words.
func countWords(s string) int {
	n := 0
	for _, field := range strings.Fields(s) {
		if strings.ContainsFunc(field, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			n++
		}
	}
	return n
}

// imperative says if a sentence is an instruction: it starts with the verb, or it has the
// verb after a condition and a comma.
func imperative(sentence string) bool {
	starts := func(text string) bool {
		fields := strings.Fields(text)
		for len(fields) > 1 && (strings.EqualFold(fields[0], "then") || strings.EqualFold(fields[0], "also")) {
			fields = fields[1:]
		}
		return len(fields) > 0 && imperatives[strings.ToLower(strings.Trim(fields[0], ",:"))]
	}
	// Only a capital letter starts a sentence: "set" in the middle of a text does not.
	if unicode.IsUpper([]rune(sentence)[0]) && starts(sentence) {
		return true
	}
	if !condition.MatchString(sentence) && !strings.HasPrefix(sentence, "Then ") {
		return false
	}
	parts := strings.Split(sentence, ", ")
	return slices.ContainsFunc(parts[1:], starts)
}

// checkText returns the problems of one file.
func checkText(name, text string, titles map[string]bool) []string {
	var problems []string
	for _, b := range blocks(text) {
		report := func(format string, args ...any) {
			problems = append(problems, fmt.Sprintf("%s:%d: ", name, b.line)+fmt.Sprintf(format, args...))
		}
		masked, inner := mask(b.text, titles)
		masked = strings.TrimSpace(masked)
		safety := safetyLabel.MatchString(masked)
		masked = safetyLabel.ReplaceAllString(masked, "")
		// A note gives information only, also in a step.
		isStep := b.kind == step && !noteLabel.MatchString(masked)
		masked = noteLabel.ReplaceAllString(masked, "")
		all := sentences(masked)
		if b.kind != cell && b.kind != title && len(all) > maxSentences {
			report("a paragraph has %d sentences (maximum %d)", len(all), maxSentences)
		}
		for _, part := range inner {
			all = append(all, sentences(part)...)
		}
		for _, s := range all {
			kindName, limit := "descriptive", maxDescriptionWords
			if safety || isStep || (b.kind != cell && imperative(s)) {
				kindName, limit = "procedural", maxProcedureWords
			}
			if n := countWords(s); b.kind != title && n > limit {
				report("a %s sentence has %d words (maximum %d): %.60q", kindName, n, limit, s)
			}
		}
		for _, s := range append([]string{masked}, inner...) {
			checkWords(s, b.kind, report)
		}
	}
	return problems
}

// checkWords checks the rules for words and verb forms in one masked text.
func checkWords(s string, k kind, report func(string, ...any)) {
	if m := contraction.FindString(s); m != "" {
		report("contraction %q (rule 4.2)", m)
	}
	if strings.Contains(s, ";") {
		report("a semicolon is not permitted (rule 8.1)")
	}
	if m := perfect.FindStringSubmatchIndex(s); m != nil {
		report("perfect tense %q (rules 3.2 and 3.4)", s[m[0]:m[3]])
	}
	if m := passiveWithBy.FindString(s); m != "" {
		report("passive voice %q (rule 3.6)", m)
	}
	lower := strings.ToLower(s)
	for _, term := range technicalTerms {
		lower = strings.ReplaceAll(lower, term, "")
		s = strings.ReplaceAll(s, term, "")
	}
	plain := " " + strings.Join(wordPattern.FindAllString(lower, -1), " ") + " "
	for phrase, alternative := range phrases {
		if strings.Contains(plain, " "+phrase+" ") {
			report("%q is not approved (use %s)", phrase, alternative)
		}
	}
	verbs := map[string]bool{}
	for _, use := range verbUses {
		for _, m := range use.FindAllStringSubmatch(s, -1) {
			word := strings.ToLower(m[1])
			if !verbs[word] {
				report("%q is not approved as a verb (use %s)", word, verbWords[word])
				verbs[word] = true
			}
		}
	}
	for _, word := range wordPattern.FindAllString(s, -1) {
		// "May" is a month.
		if word == "May" {
			continue
		}
		low := strings.ToLower(word)
		if alternative, ok := badWords[low]; ok {
			report("%q is not approved (use %s)", low, alternative)
		}
		// A title can use the "-ing" form as a technical noun (rule 3.5).
		for _, part := range strings.Split(low, "-") {
			base := strings.TrimSuffix(part, "s")
			if k != title && len(base) > 4 && strings.HasSuffix(base, "ing") && !ingWords[part] && base != "thing" && badWords[part] == "" {
				report("\"-ing\" form %q (rule 3.5): only approved words and technical nouns", part)
			}
		}
	}
}
