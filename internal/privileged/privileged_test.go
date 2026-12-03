package privileged

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

type call struct {
	name  string
	args  []string
	stdin string
}

type fakeRunner struct {
	calls   []call
	results []result
}

type result struct {
	out string
	err error
}

func (f *fakeRunner) Run(_ context.Context, stdin io.Reader, name string, args ...string) ([]byte, error) {
	in, _ := io.ReadAll(stdin)
	f.calls = append(f.calls, call{name, args, string(in)})
	r := f.results[len(f.calls)-1]
	return []byte(r.out), r.err
}

func elevator(r *fakeRunner, root, tty, interactive bool) Elevator {
	return Elevator{Runner: r, Interactive: interactive, isRoot: func() bool { return root }, isTTY: func() bool { return tty }}
}

var errExit = errors.New("exit status 1")

func TestRootRunsDirectly(t *testing.T) {
	r := &fakeRunner{results: []result{{}}}
	if err := elevator(r, true, false, false).Run(context.Background(), strings.NewReader("x"), "id", "-u"); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.calls[0].name != "id" || r.calls[0].stdin != "x" {
		t.Fatalf("calls = %+v", r.calls)
	}
}

func TestSudoNonInteractiveSuccess(t *testing.T) {
	r := &fakeRunner{results: []result{{}}}
	if err := elevator(r, false, false, false).Run(context.Background(), nil, "/bin/helper", "hosts-sync"); err != nil {
		t.Fatal(err)
	}
	got := r.calls[0]
	if got.name != "sudo" || strings.Join(got.args, " ") != "-n -- /bin/helper hosts-sync" {
		t.Fatalf("call = %+v", got)
	}
}

func TestPasswordRequiredWithoutTTY(t *testing.T) {
	r := &fakeRunner{results: []result{{out: "sudo: a password is required", err: errExit}}}
	err := elevator(r, false, false, true).Run(context.Background(), nil, "true")
	if !errs.Is(err, errs.SetupRequired) {
		t.Fatalf("err = %v, want setup_required", err)
	}
}

func TestPasswordRequiredInteractiveRetries(t *testing.T) {
	r := &fakeRunner{results: []result{{out: "sudo: a password is required", err: errExit}, {}}}
	if err := elevator(r, false, true, true).Run(context.Background(), strings.NewReader("data"), "true"); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 || strings.Join(r.calls[1].args, " ") != "-- true" || r.calls[1].stdin != "data" {
		t.Fatalf("calls = %+v", r.calls)
	}
}

func TestCommandFailure(t *testing.T) {
	r := &fakeRunner{results: []result{{out: "boom", err: errExit}}}
	err := elevator(r, false, true, true).Run(context.Background(), nil, "false")
	if !errs.Is(err, errs.ProcessFailed) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}
