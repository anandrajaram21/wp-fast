package errs

import (
	"context"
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
	} else if e.Message != `context: site "x" not found` {
		t.Fatalf("outer context lost: %q", e.Message)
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

func TestAsPreservesNestedHintAndCancellation(t *testing.T) {
	inner := New(InvalidInput, "bad domain").WithHint("use .local")
	outer := Wrap(inner, InvalidInput, "wpf.json")
	if got := As(outer); got.Hint != "use .local" {
		t.Fatalf("expected nested hint to be preserved, got %+v", got)
	}

	outerWithHint := outer.WithHint("override hint")
	if got := As(outerWithHint); got.Hint != "override hint" {
		t.Fatalf("expected outer hint to win, got %+v", got)
	}

	emptyMsg := Wrap(errors.New("underlying"), ProcessFailed, "")
	if got := As(emptyMsg); got.Message != "underlying" {
		t.Fatalf("empty outer message should not prepend colon: %q", got.Message)
	}

	canceled := fmt.Errorf("fetch: %w", context.Canceled)
	if got := As(canceled); got.Code != Cancelled || ExitCode(canceled) != 130 {
		t.Fatalf("context.Canceled should map to Cancelled (130), got %+v (exit %d)", got, ExitCode(canceled))
	}
	if !Is(canceled, Cancelled) {
		t.Fatal("Is(context.Canceled, Cancelled) should be true")
	}
}
