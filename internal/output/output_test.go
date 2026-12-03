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

func TestStyleDisabledOnNonTTYAndNoColor(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "")
	t.Setenv("CLICOLOR", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	var buf bytes.Buffer
	if ColorEnabled(&buf) {
		t.Fatal("bytes.Buffer should not enable color by default")
	}

	t.Setenv("FORCE_COLOR", "1")
	if !ColorEnabled(&buf) {
		t.Fatal("FORCE_COLOR=1 should enable color")
	}

	t.Setenv("NO_COLOR", "1")
	if ColorEnabled(&buf) {
		t.Fatal("NO_COLOR=1 must override FORCE_COLOR")
	}
}

func TestTableANSIAlignmentAndPlainMode(t *testing.T) {
	t.Setenv("CLICOLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	var plain bytes.Buffer
	Table(&plain, []string{"NAME", "STATUS", "URL"}, [][]string{
		{"shop", "running", "https://shop.local"},
		{"blog", "stopped", "https://blog.local"},
	})
	if strings.Contains(plain.String(), "\x1b[") {
		t.Fatalf("plain table must not contain ANSI escapes: %q", plain.String())
	}
	if !strings.Contains(plain.String(), "NAME  STATUS   URL\n") {
		t.Fatalf("unexpected plain table:\n%s", plain.String())
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	var styled bytes.Buffer
	st := StyleFor(&styled)
	Table(&styled, []string{"NAME", "STATUS", "URL"}, [][]string{
		{st.Bold("shop"), st.Status("running"), st.URL("https://shop.local")},
		{st.Bold("blog"), st.Status("stopped"), st.URL("https://blog.local")},
	})
	lines := strings.Split(strings.TrimRight(styled.String(), "\n"), "\n")
	if len(lines) != 4 { // header + rule + 2 rows
		t.Fatalf("expected 4 lines (with header rule), got %d:\n%s", len(lines), styled.String())
	}
	// Every row should align to the same visible width.
	w2 := visibleWidth(lines[2])
	w3 := visibleWidth(lines[3])
	if w2 != w3 {
		t.Fatalf("styled rows misaligned: row1 width=%d, row2 width=%d\n%s", w2, w3, styled.String())
	}
}

func TestKVPlainAndStyled(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var plain bytes.Buffer
	KV(&plain, [][2]string{{"Name", "shop"}, {"Empty", ""}, {"URL", "https://shop.local"}})
	if strings.Contains(plain.String(), "\x1b[") {
		t.Fatalf("plain KV must not contain ANSI escapes: %q", plain.String())
	}
	if strings.Contains(plain.String(), "Empty") {
		t.Fatalf("empty value should be skipped: %q", plain.String())
	}
}
