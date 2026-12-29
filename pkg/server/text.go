package server

import (
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxNameLen is the maximum length of a one-line name, in characters: the alias of a
	// host, the description of a CIDR, and the name in an acknowledgement.
	maxNameLen = 255
	// maxTextLen is the maximum length of a free text, in characters: the notes of a host,
	// the reason of an exclusion rule, and the note of an acknowledgement.
	maxTextLen = 2000
)

// A text that is not UTF-8 is an error in checkName and checkText. This applies to the CSV
// import, which has the bytes of the file. In a JSON request, encoding/json replaces each
// byte that is not UTF-8 with U+FFFD before these checks, so DINIS saves the text with that
// character.

// checkName returns s as a one-line name. Each control character (a tab or a line break,
// for example) and each sequence of white space becomes one space. The spaces at the two
// ends are removed. DINIS shows a name in one line of a table, and it sends the alias and
// the CIDR description to InfluxDB as a tag.
//
// subject is the start of the error text, for example "the alias is".
func checkName(subject, s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%s not UTF-8", subject)
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if n := utf8.RuneCountInString(s); n > maxNameLen {
		return "", fmt.Errorf("%s too long: %d characters, the maximum is %d", subject, n, maxNameLen)
	}
	return s, nil
}

// checkText checks a free text. A free text can have more than one line, and DINIS does not
// change it.
//
// subject is the start of the error text, for example "the notes are".
func checkText(subject, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s not UTF-8", subject)
	}
	if n := utf8.RuneCountInString(s); n > maxTextLen {
		return fmt.Errorf("%s too long: %d characters, the maximum is %d", subject, n, maxTextLen)
	}
	return nil
}

// writeTextError answers 400 with an error of checkName or checkText as a sentence.
func writeTextError(w http.ResponseWriter, err error) {
	msg := err.Error()
	writeError(w, http.StatusBadRequest, strings.ToUpper(msg[:1])+msg[1:])
}

// checkAcknowledgement checks the two text fields of an acknowledgement: the name of the
// person (ackBy) and the note. It returns the name as a one-line name.
func checkAcknowledgement(ackBy, note string) (string, error) {
	name, err := checkName("the name (ackBy) is", ackBy)
	if err != nil {
		return "", err
	}
	if err := checkText("the note is", note); err != nil {
		return "", err
	}
	return name, nil
}
