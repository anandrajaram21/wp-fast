package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/services"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// wpCLI returns a WP-CLI runner for a site, regenerating its PHP config if needed.
func (a *App) wpCLI(ctx context.Context, s *site.Site, p *prepared) (wp.CLI, error) {
	if p == nil {
		var err error
		if p, err = a.prepare(ctx, s.Manifest); err != nil {
			return wp.CLI{}, err
		}
	}
	l := a.Layout(s)
	opts := a.phpOptions(s, p)
	if !fileExists(l.PHPCLIIni()) {
		if err := services.WritePHPConfig(l, opts); err != nil {
			return wp.CLI{}, err
		}
	}
	return wp.CLI{
		PHP:     p.php.CLI,
		Ini:     l.PHPCLIIni(),
		Phar:    p.wpcli,
		WebRoot: s.WebRoot(),
		URL:     a.URLs.Home(s),
		Env:     services.PHPEnv(l, opts),
	}, nil
}

// IO bundles standard streams for passthrough commands.
type IO struct {
	In       io.Reader
	Out, Err io.Writer
}

// WP runs WP-CLI against a site with the caller's stdio and returns its exit code.
func (a *App) WP(ctx context.Context, query string, args []string, stdio IO) (int, error) {
	s, err := a.Site(query)
	if err != nil {
		return 1, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return 1, err
	}
	cli, err := a.wpCLI(ctx, s, nil)
	if err != nil {
		return 1, err
	}
	cmd := cli.Command(ctx, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdio.In, stdio.Out, stdio.Err
	if wd := a.Cwd; strings.HasPrefix(wd, s.WebRoot()) {
		cmd.Dir = wd // let relative paths (e.g. `wp eval-file ./x.php`) work from inside the site
	}
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState != nil {
			return cmd.ProcessState.ExitCode(), nil
		}
		return 1, errs.Wrap(err, errs.ProcessFailed, "run wp-cli")
	}
	return 0, nil
}

// WPOutput is the captured result of a WP-CLI invocation.
type WPOutput struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// WPCapture runs WP-CLI and captures its output (for agents / MCP).
func (a *App) WPCapture(ctx context.Context, query string, args []string) (*WPOutput, error) {
	var out, errb strings.Builder
	code, err := a.WP(ctx, query, args, IO{In: strings.NewReader(""), Out: &out, Err: &errb})
	if err != nil {
		return nil, err
	}
	return &WPOutput{ExitCode: code, Stdout: out.String(), Stderr: errb.String()}, nil
}

// EvalPHP runs PHP code inside the loaded WordPress environment (like `wp eval-file`).
func (a *App) EvalPHP(ctx context.Context, query, code string) (*WPOutput, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, "<?php") {
		code = "<?php\n" + code
	}
	f, err := os.CreateTemp(a.Paths.SiteRun(s.ID), "eval-*.php")
	if err != nil {
		if err := os.MkdirAll(a.Paths.SiteRun(s.ID), 0o755); err != nil {
			return nil, err
		}
		if f, err = os.CreateTemp(a.Paths.SiteRun(s.ID), "eval-*.php"); err != nil {
			return nil, err
		}
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(code); err != nil {
		f.Close()
		return nil, err
	}
	f.Close()
	return a.WPCapture(ctx, s.ID, []string{"eval-file", filepath.Clean(f.Name())})
}
