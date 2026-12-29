package alerts

import (
	"strconv"
	"testing"
)

// TEMPORARY, for one run of CI. The commit after this one removes the file.
//
// This test fails only with an int of 32 bits. It shows that the step "Run Tests for a
// 32-bit Platform" of CI runs 32-bit code on the runner, and that the step can fail.
func TestTemporaryFaultFor32Bits(t *testing.T) {
	if strconv.IntSize == 32 {
		t.Fatal("temporary fault: an int has 32 bits in this run")
	}
}
