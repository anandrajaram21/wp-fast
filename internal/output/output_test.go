package output

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

func TestPrinterJSONAndHuman(t *testing.T) {
	var out, errBuf bytes.Buffer
	p := &Printer{JSON: true, Out: &out, Err: &errBuf}
	if err := p.Result(map[string]string{"name": "shop"}, func(w io.Writer) {
		_, _ = io.WriteString(w, "human")
	}); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid json: %v (%s)", err, out.String())
	}
	if got["name"] != "shop" {
		t.Fatalf("got %v", got)
	}

	out.Reset()
	p.Error(errs.New(errs.NotFound, "missing").WithHint("run wpf list"))
	var errDoc struct {
		Error errs.Error `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &errDoc); err != nil {
		t.Fatalf("invalid error json: %v (%s)", err, out.String())
	}
	if errDoc.Error.Code != errs.NotFound || errDoc.Error.Hint != "run wpf list" {
		t.Fatalf("unexpected error payload: %+v", errDoc.Error)
	}
	if errBuf.Len() != 0 {
		t.Fatalf("stderr should be empty in JSON mode, got %q", errBuf.String())
	}
}

func TestPrinterQuietAndConcurrency(t *testing.T) {
	var out, errBuf bytes.Buffer
	p := &Printer{Quiet: true, Out: &out, Err: &errBuf}
	p.Progress("suppressed")
	if errBuf.Len() != 0 {
		t.Fatalf("expected quiet mode to suppress progress, got %q", errBuf.String())
	}

	p.Quiet = false
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			p.Progress("step %d", n)
			p.Warn("warn %d", n)
		}(i)
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSpace(errBuf.String()), "\n")
	if len(lines) != 40 {
		t.Fatalf("expected 40 lines, got %d", len(lines))
	}
}
