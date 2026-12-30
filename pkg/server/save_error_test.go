package server

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

// The answer for a change that DINIS cannot save has the error of the operating system, and
// no other part of the save error. The error of the operating system is a fixed text. Each
// other part of a save error can have the path of the data file.
func TestSaveErrorAnswer(t *testing.T) {
	const start = "DINIS cannot save the change"
	const end = ", and it did not make the change. The log of DINIS has the full error."
	const dir = "/secret/dir"
	const tmp = dir + "/dinis.json.tmp"

	for _, tc := range []struct {
		name  string
		err   error
		cause string // the error of the operating system; empty: the answer does not have one
	}{
		{"the disk is full", fmt.Errorf("failed to write tmp file: %w", &fs.PathError{Op: "write", Path: tmp, Err: syscall.ENOSPC}), syscall.ENOSPC.Error()},
		{"no permission", fmt.Errorf("failed to create tmp file: %w", &fs.PathError{Op: "open", Path: tmp, Err: syscall.EACCES}), syscall.EACCES.Error()},
		{"a read-only file system", fmt.Errorf("failed to create directory %s: %w", dir, &fs.PathError{Op: "mkdir", Path: dir, Err: syscall.EROFS}), syscall.EROFS.Error()},
		{"the rename fails", fmt.Errorf("failed to atomic rename tmp file: %w", &os.LinkError{Op: "rename", Old: tmp, New: dir + "/dinis.json", Err: syscall.EXDEV}), syscall.EXDEV.Error()},
		{"no error of the operating system", fmt.Errorf("failed to encode store data: %w", errors.New("json: unsupported value in "+dir)), ""},
		{"a path error with another error in it", fmt.Errorf("failed to close tmp file: %w", &fs.PathError{Op: "close", Path: tmp, Err: errors.New("cannot close " + tmp)}), ""},
		{"an error with no text", errors.New(""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := start + end
			if tc.cause != "" {
				want = start + " (" + tc.cause + ")" + end
			}
			got := saveErrorAnswer(tc.err)
			if got != want {
				t.Errorf("saveErrorAnswer gives %q, expected %q", got, want)
			}
			if strings.Contains(got, "secret") || strings.Contains(got, "dinis.json") {
				t.Errorf("the answer has a part of the path: %q", got)
			}
		})
	}
}

// On Linux, the answer for a full disk has this text. The other tests make the text of the
// operating system with the syscall package, so they do not show it.
func TestSaveErrorAnswerForAFullDisk(t *testing.T) {
	if syscall.ENOSPC.Error() != "no space left on device" {
		t.Skipf("this system has another text for ENOSPC: %q", syscall.ENOSPC.Error())
	}
	err := fmt.Errorf("failed to write tmp file: %w", &fs.PathError{Op: "write", Path: "/data/dinis.json.tmp", Err: syscall.ENOSPC})
	want := "DINIS cannot save the change (no space left on device), and it did not make the change. The log of DINIS has the full error."
	if got := saveErrorAnswer(err); got != want {
		t.Errorf("saveErrorAnswer gives %q, expected %q", got, want)
	}
}

// loggedPath gives a path of up to maxLoggedPathLen bytes in full, and only the start of a
// longer path. The path is in quotes, so the result is one line.
func TestLoggedPath(t *testing.T) {
	longest := "/api/hosts/" + strings.Repeat("a", maxLoggedPathLen-len("/api/hosts/"))
	almost := strings.Repeat("a", maxLoggedPathLen-1)
	for _, tc := range []struct {
		name, path, want string
	}{
		{"a path of the API", "/api/hosts/192.0.2.5/meta", `"/api/hosts/192.0.2.5/meta"`},
		{"a path with a line break", "/api/hosts/192.0.2.5/meta/\nline", `"/api/hosts/192.0.2.5/meta/\nline"`},
		{"a path of the maximum length", longest, `"` + longest + `"`},
		{"a path that is one byte longer", longest + "b", `"` + longest + `"...`},
		{"a cut in a character of two bytes", almost + "é", `"` + almost + `\xc3"...`},
		{"a long path of bytes that are not characters", strings.Repeat("\xff", maxLoggedPathLen+100), `"` + strings.Repeat(`\xff`, maxLoggedPathLen) + `"...`},
		{"no path", "", `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := loggedPath(&http.Request{URL: &url.URL{Path: tc.path}})
			if got != tc.want {
				t.Errorf("loggedPath gives %s for a path of %d bytes, expected %s", got, len(tc.path), tc.want)
			}
			if strings.ContainsAny(got, "\r\n") {
				t.Errorf("the result has a line break: %q", got)
			}
			// The longest result: each of the bytes as 4 characters, the 2 quotes, the 3 dots
			if limit := 4*maxLoggedPathLen + 5; len(got) > limit {
				t.Errorf("the result has %d bytes, expected a maximum of %d", len(got), limit)
			}
		})
	}
}

// writeSaveError answers 500 with the text of saveErrorAnswer, and it writes one line to the
// log. The line has the path of the request in quotes, so a path with a line break cannot
// start a new line in the log. (The handler of /api/hosts/ does not look at the text after
// the action of a path, so a request with such a path can get to a save.)
func TestWriteSaveErrorWritesOneLineToTheLog(t *testing.T) {
	srv, _, cleanup := setupTestServer(t)
	defer cleanup()
	logged := captureLog(t)
	saveErr := fmt.Errorf("failed to write tmp file: %w", &fs.PathError{Op: "write", Path: "/data/dinis.json.tmp", Err: syscall.ENOSPC})
	req := httptest.NewRequest(http.MethodPut, "/api/hosts/192.0.2.5/meta/%0A2026%2F12%2F29%20%5BDINIS%5D%20a%20line%20of%20the%20client", nil)
	rec := httptest.NewRecorder()

	srv.writeSaveError(rec, req, saveErr)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected 500, got %d", rec.Code)
	}
	if want := `{"error":"` + saveErrorAnswer(saveErr) + `"}` + "\n"; rec.Body.String() != want {
		t.Errorf("the answer is %q, expected %q", rec.Body.String(), want)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("the answer has the content type %q, expected application/json", got)
	}
	got := logged.String()
	if strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") {
		t.Errorf("expected one line in the log, got: %q", got)
	}
	want := `[DINIS] Cannot save the change of the request PUT "/api/hosts/192.0.2.5/meta/\n2026/12/29 [DINIS] a line of the client": ` + saveErr.Error() + ". DINIS did not make the change.\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("expected the line of the log to end with %q, got: %q", want, got)
	}
}
