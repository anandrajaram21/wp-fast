package app

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/site"
	"github.com/anandrajaram21/wp-fast/internal/wp"
)

// LoginResult is a one-time admin login link.
type LoginResult struct {
	URL       string    `json:"url"`
	User      string    `json:"user"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Login creates a one-time link that logs the browser in (default: first administrator).
func (a *App) Login(ctx context.Context, query, user, redirect string) (*LoginResult, error) {
	s, err := a.Site(query)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRunning(ctx, s); err != nil {
		return nil, err
	}
	link, expiresAt, err := a.loginLink(s, user, redirect)
	if err != nil {
		return nil, err
	}
	who := user
	if who == "" {
		who = "(first administrator)"
	}
	return &LoginResult{URL: link, User: who, ExpiresAt: expiresAt}, nil
}

const loginTTL = 5 * time.Minute

func (a *App) loginLink(s *site.Site, user, redirect string) (string, time.Time, error) {
	if redirect != "" {
		u, err := url.Parse(redirect)
		if err != nil {
			return "", time.Time{}, errs.Wrap(err, errs.InvalidInput, "invalid redirect URL %q", redirect)
		}
		if u.IsAbs() {
			host := strings.ToLower(u.Hostname())
			allowed := s.Hostnames()
			isSubdomain := s.Manifest.Multisite == site.MultisiteSubdomain && strings.HasSuffix(host, "."+s.Manifest.Domain)
			if !slices.Contains(allowed, host) && !isSubdomain {
				return "", time.Time{}, errs.New(errs.InvalidInput, "redirect host %q does not belong to site %q", host, s.Name).
					WithHint("use a relative path such as /wp-admin/plugins.php or a URL on %s", s.Manifest.Domain)
			}
		} else {
			if strings.HasPrefix(redirect, "//") {
				return "", time.Time{}, errs.New(errs.InvalidInput, "protocol-relative redirect %q is not allowed", redirect)
			}
			redirect = a.URLs.Home(s) + "/" + strings.TrimLeft(redirect, "/")
		}
	}
	tok, err := wp.IssueLoginToken(a.Layout(s).LoginDir(), user, redirect, loginTTL)
	if err != nil {
		return "", time.Time{}, err
	}
	return a.URLs.Home(s) + "/?wpf_login=" + tok.Token, tok.Expires.UTC(), nil
}
