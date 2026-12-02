package app

import (
	"context"
	"net/url"
	"time"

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
	link, err := a.loginLink(s, user, redirect)
	if err != nil {
		return nil, err
	}
	who := user
	if who == "" {
		who = "(first administrator)"
	}
	return &LoginResult{URL: link, User: who, ExpiresAt: time.Now().Add(loginTTL)}, nil
}

const loginTTL = 5 * time.Minute

func (a *App) loginLink(s *site.Site, user, redirect string) (string, error) {
	if redirect != "" {
		if u, err := url.Parse(redirect); err == nil && !u.IsAbs() {
			redirect = a.URLs.Home(s) + "/" + trimLeadingSlash(redirect)
		}
	}
	tok, err := wp.IssueLoginToken(a.Layout(s).LoginDir(), user, redirect, loginTTL)
	if err != nil {
		return "", err
	}
	return a.URLs.Home(s) + "/?wpf_login=" + tok.Token, nil
}

func trimLeadingSlash(s string) string {
	for len(s) > 0 && s[0] == '/' {
		s = s[1:]
	}
	return s
}
