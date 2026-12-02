package errs

import (
	"errors"
	"fmt"
	"testing"
)

func TestAsAndExitCode(t *testing.T) {
	base := New(NotFound, "site %q not found", "x").WithHint("run wpf list")
	wrapped := fmt.Errorf("context: %w", base)
	if !Is(wrapped, NotFound) || ExitCode(wrapped) != 3 {
		t.Fatalf("wrapped error lost its code: %v", wrapped)
	}
	if e := As(wrapped); e.Hint != "run wpf list" {
		t.Fatalf("hint lost: %+v", e)
	}
	if e := As(errors.New("boom")); e.Code != Internal || ExitCode(e) != 1 {
		t.Fatalf("plain errors should be internal: %+v", e)
	}
	w := Wrap(errors.New("dial unix: no such file"), NotRunning, "connect")
	if As(w).Message != "connect: dial unix: no such file" {
		t.Fatalf("cause should be flattened into the message: %q", As(w).Message)
	}
	if ExitCode(nil) != 0 {
		t.Fatal("nil should exit 0")
	}
}
