package daemon

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/config"
	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/router"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/supervisor"
)

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "wpfd-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestAPIRoundTripAndValidation(t *testing.T) {
	home := shortTempDir(t)
	p := paths.Paths{Home: home}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{
		paths:     p,
		cfg:       config.Defaults(),
		reg:       site.NewRegistry(p.Registry()),
		sup:       supervisor.New(nil),
		router:    router.New(router.Config{}),
		started:   time.Now(),
		desired:   map[string]bool{},
		starting:  map[string]int{},
		errors:    map[string]string{},
		siteLocks: map[string]*sync.Mutex{},
		logs:      newLogFiles(),
		shutdown:  make(chan bool, 1),
	}

	ln, err := net.Listen("unix", p.DaemonSocket())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d.api(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	c := NewClient(p)
	ctx := context.Background()

	st, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.PID != os.Getpid() || len(st.Sites) != 0 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Unknown registered site ID returns structured NotFound.
	if got, err := c.StartSite(ctx, "deadbeef"); !errs.Is(err, errs.NotFound) || got != nil {
		t.Fatalf("StartSite unknown = (%v, %v), want (nil, not_found)", got, err)
	}

	// Invalid site ID is rejected with InvalidInput before locking.
	if _, err := c.StartSite(ctx, "../evil"); !errs.Is(err, errs.InvalidInput) {
		t.Fatalf("StartSite invalid id = %v, want invalid_input", err)
	}

	// Reload succeeds.
	if err := c.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	// Cancelled context maps to Cancelled, not Unavailable ("daemon is not running").
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Status(cctx); !errs.Is(err, errs.Cancelled) {
		t.Fatalf("cancelled Status = %v, want cancelled", err)
	}
}

func TestCombineStartErrorsPreservesBothHints(t *testing.T) {
	dbErr := errs.New(errs.ProcessFailed, "db failed").WithHint("db log tail")
	phpErr := errs.New(errs.ProcessFailed, "php failed").WithHint("php log tail")
	combined := combineStartErrors(dbErr, phpErr)
	e := errs.As(combined)
	if !strings.Contains(e.Message, "db failed") || !strings.Contains(e.Message, "php failed") {
		t.Fatalf("missing message: %q", e.Message)
	}
	if !strings.Contains(e.Hint, "db log tail") || !strings.Contains(e.Hint, "php log tail") {
		t.Fatalf("missing hint: %q", e.Hint)
	}
}

func TestLogFilesPartialOpenDoesNotLeak(t *testing.T) {
	dir := t.TempDir()
	// Make a directory at errorLog path so opening it as a file fails while access succeeds.
	errDir := filepath.Join(dir, "errdir")
	if err := os.MkdirAll(errDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lf := newLogFiles()
	a, b := lf.open("site1", filepath.Join(dir, "access.log"), errDir)
	if a != nil || b != nil {
		t.Fatalf("expected (nil, nil) on partial failure, got (%v, %v)", a, b)
	}
	if len(lf.files) != 0 {
		t.Fatalf("expected empty files map, got %d", len(lf.files))
	}
}
