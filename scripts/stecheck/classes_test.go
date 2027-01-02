package stecheck

import (
	"strings"
	"testing"
)

// data returns n more words and a period.
func data(n int) string {
	return strings.Repeat(" data", n) + "."
}

// The classes that an independent review found: the check did not find them, or it gave a
// problem for a correct text.
func TestCheckTextClasses(t *testing.T) {
	const long = "a procedural sentence has 21 words (maximum 20)"
	for _, test := range []struct {
		name string
		text string
		want []string // a part of each problem, in sequence
	}{
		// Instructions that do not start with their verb
		{"instruction after a condition", "If the host is up, set" + data(15), []string{long}},
		{"instruction after two parts", "In this condition, if it is up, then open" + data(12), []string{long}},
		{"instruction after Then", "Then copy" + data(19), []string{long}},
		{"Start", "Start" + data(20), []string{long}},
		{"Open", "Open" + data(20), []string{long}},
		{"Run", "Run" + data(20), []string{long}},
		{"condition with a description", "If the host is up, DINIS sends" + data(14), nil},

		// Text of a numbered step
		{"paragraph of a step", "1. Copy it.\n\n   The" + data(20), []string{"x.md:3: " + long}},
		{"line after a code block of a step", "1. Copy it:\n   ```\n   x\n   ```\n   The" + data(20), []string{"x.md:5: " + long}},
		{"list in a step", "1. Do this:\n   - The" + data(20), []string{long}},
		{"paragraph of a list in a step", "1. Do this:\n   - It.\n\n   The" + data(20), []string{long}},
		{"note in a step", "1. Do this.\n\n   **NOTE:** The" + data(20), nil},
		{"paragraph after the steps", "1. Do this.\n\nThe" + data(20), nil},

		// Perfect tenses
		{"has run", "The job has run.", []string{`perfect tense "has run"`}},
		{"has begun", "The sweep has begun.", []string{`perfect tense "has begun"`}},
		{"has always been", "It has always been so.", []string{`perfect tense "has always been"`}},
		{"have not yet become", "They have not become hosts.", []string{"perfect tense"}},

		// Quote marks and emphasis
		{"a quote mark with no partner", `A 5" disk. We utilize the "x" value.`, []string{`"utilize"`}},
		{"two quoted texts", `"a; b" and "c; d" are texts.`, nil},
		{"built-in is an adjective", "DINIS had built-in alerts.", nil},
		{"quoted text in parentheses", `The text ("a; b") is here.`, nil},
		{"sentences that end in italics", "*The" + data(13) + "* *The" + data(13) + "*", nil},
		{"sentences that end with underscores", "_The" + data(13) + "_ _The" + data(13) + "_", nil},

		// Words that are verbs
		{"work", "These steps do not work.", []string{`"work" is not approved as a verb`}},
		{"test", "It changes the DINIS that it tests.", []string{`"tests" is not approved as a verb`}},
		{"Test at the start", "Test the file.", []string{`"test" is not approved as a verb`}},
		{"end with a preposition", "The version ends with this.", []string{`"ends" is not approved as a verb`}},
		{"ended", "The outage ended.", []string{`"ended" is not approved as a verb`}},
		{"restart after to", "It is necessary to restart DINIS.", []string{`"restart" is not approved as a verb`}},
		{"restart after and", "Stop it and restart the service.", []string{`"restart" is not approved as a verb`}},
		{"restarted", "DINIS restarted.", []string{`"restarted" is not approved as a verb`}},
		{"nouns", "Do a test of the work at the end. The tests show the start and end of each restart.", nil},
		{"noun after a preposition", "At the end the file is there. After a restart, work in parallel starts.", nil},

		// More words
		{"details", "Read the details.", []string{`"details" is not approved`}},
		{"comparison", "The comparison is here.", []string{`"comparison" is not approved (use COMPARE`}},
		{"gap", "The data has no gaps.", []string{`"gaps" is not approved`}},
		{"increase as a noun", "The increase is small.", []string{`"the increase" is not approved`}},
		{"increase as a verb", "These values increase.", nil},
		{"part of a hyphenated word", "The name is case-sensitive.", nil},
		{"noun restart", "A restart is not sufficient.", nil},
		{"advice for instead", "Use it instead.", []string{`"and not"`}},
		{"advice for old", "The old file is here.", []string{"say which version"}},

		// Parentheses, block quotes and indented code
		{"word in parentheses", "The host (we utilize it) is up.", []string{`"utilize"`}},
		{"contraction in parentheses", "The host (it isn't down) is up.", []string{"contraction"}},
		{"code block in a block quote", "> ```\n> We utilize it.\n> ```", nil},
		{"step in a block quote", "> 1. The" + data(20), []string{long}},
		{"text in a block quote", "> We utilize it.", []string{`"utilize"`}},
		{"indented code", "Text:\n\n    We utilize it; don't.\n    We utilize it.\n\nThe end.", nil},
		{"indented code after a list", "- a\n\nText.\n\n    We utilize it.", nil},
		{"indented text of a list item", "- a\n\n    We utilize it.", []string{`"utilize"`}},
		{"indented line of a paragraph", "The host\n    utilizes it.", []string{`"utilizes"`}},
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

// TestEachWordOfTheList keeps the list: a word that someone removes makes this test fail.
func TestEachWordOfTheList(t *testing.T) {
	const words = "ability additional allow allows allowed allowing amount already another " +
		"any appear appears appeared arrive arrives arrived assist assists attempt attempts " +
		"attempted avoid avoids avoided begin begins began big both bring brings capable case " +
		"cases cease ceases checked checking choose chooses chose chosen commence commences " +
		"comparison comparisons confirm confirms covers covered decide decides decided delay " +
		"delays detail details determine determines determined displayed either enough ensure " +
		"ensures ensured every exceed exceeds exceeded exist exists fail fails failed false " +
		"few following gap gaps happen happens happened however indicate indicates indicated " +
		"initiate initiates instead insufficient just later lose loses maintain maintains " +
		"maintained may modify modifies modified need needs needed never noisy notify " +
		"notifies observe observes obtain obtains obtained old older oldest omit omits once " +
		"option options per perform performs performed permit permits prohibit prohibits " +
		"provide provides provided reach reaches reached real reduce reduces reduced remain " +
		"remains remained require requires required retain retains several shall should " +
		"specific still stored successful terminate terminates tested therefore true upon " +
		"utilize utilizes utilized valid various verify verifies verified via whether whilst " +
		"whole within works worked would wrong yet e.g i.e etc he she him her his hers"
	for _, word := range strings.Fields(words) {
		got := checkText("x.md", "The "+word+" data.", nil)
		if len(got) != 1 || !strings.Contains(got[0], `"`+word+`" is not approved`) {
			t.Errorf("%s: got %q", word, got)
		}
	}
	for _, phrase := range []string{"prior to", "an increase", "the increase"} {
		got := checkText("x.md", "It is "+phrase+" data.", nil)
		if len(got) != 1 || !strings.Contains(got[0], `"`+phrase+`" is not approved`) {
			t.Errorf("%s: got %q", phrase, got)
		}
	}
}
