package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

// envInt gives the number of an environment variable. A variable that is not set or that is
// empty gives the default, with no error. For each other value, the number is the same as
// before: the result of strconv.Atoi, or the default if strconv.Atoi cannot read the value.
// The error is new. Before, DINIS used the default for such a value and said nothing. The
// text of the error says if the value is not a whole number, or if it is a whole number
// that does not fit an int.
func TestEnvInt(t *testing.T) {
	const key, fallback = "DINIS_TEST_ENV_INT", 4321
	const cannotRead, tooLarge, tooSmall = "as a whole number", "is too large for DINIS", "is too small for DINIS"
	for _, tc := range []struct {
		value   string
		want    int
		wantErr string // a text of the error; "" is no error
	}{
		{"", fallback, ""},
		{"9000", 9000, ""},
		{"0", 0, ""},
		{"-5", -5, ""},
		{"+7", 7, ""},
		// Always a decimal number: a zero before the digits does not make an octal number
		{"010", 10, ""},
		{"80a", fallback, cannotRead},
		{"10k", fallback, cannotRead},
		{"365d", fallback, cannotRead},
		{" 8080", fallback, cannotRead},
		{"8080 ", fallback, cannotRead},
		{"8080\n", fallback, cannotRead},
		{"8080.0", fallback, cannotRead},
		{"1e3", fallback, cannotRead},
		// The flag package reads these two values (-port 0x1F90 is the port 8080). In a
		// variable they were never numbers for DINIS.
		{"0x1F90", fallback, cannotRead},
		{"8_080", fallback, cannotRead},
		{"-", fallback, cannotRead},
		{"+", fallback, cannotRead},
		{"--5", fallback, cannotRead},
		{"eight", fallback, cannotRead},
		// Digits of another script
		{"\u0668\u0660", fallback, cannotRead},
		// Whole numbers that do not fit an int, with 64 bits and with 32 bits
		{"99999999999999999999", fallback, tooLarge},
		{"+99999999999999999999", fallback, tooLarge},
		{"-99999999999999999999", fallback, tooSmall},
		// Not numbers. For them, the error of strconv.Atoi is "value out of range": the
		// digits are too large a number before strconv.Atoi gets to the other characters.
		{"99999999999999999999abc", fallback, cannotRead},
		{"-99999999999999999999 ", fallback, cannotRead},
	} {
		t.Setenv(key, tc.value)
		got, err := envInt(key, fallback)

		// The number that DINIS used before, for the same value
		before := fallback
		if i, atoiErr := strconv.Atoi(tc.value); tc.value != "" && atoiErr == nil {
			before = i
		}
		if got != tc.want || got != before {
			t.Errorf("envInt with the value %q gives %d, expected %d (before: %d)", tc.value, got, tc.want, before)
		}
		if tc.wantErr == "" {
			if err != nil {
				t.Errorf("envInt with the value %q: expected no error, got: %v", tc.value, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), strconv.Quote(tc.value)) {
			t.Errorf("envInt with the value %q: expected an error with the text %q and with the value in quotes, got: %v", tc.value, tc.wantErr, err)
		}
	}

	// A variable that is not set. At the end of the test, t.Setenv makes the variable as it
	// was before the test.
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if got, err := envInt(key, fallback); got != fallback || err != nil {
		t.Errorf("envInt with a variable that is not set gives %d, %v; expected %d and no error", got, err, fallback)
	}

	// Why envInt does not use the kind of the error of strconv.Atoi for its text
	if _, err := strconv.Atoi("99999999999999999999abc"); !errors.Is(err, strconv.ErrRange) {
		t.Errorf("strconv.Atoi gives the error %v for digits with letters after them, expected a range error. The comment of isWholeNumber is not true for this version of Go.", err)
	}
}
