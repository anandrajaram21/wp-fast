package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
)

// MailMessage summarizes a captured email.
type MailMessage struct {
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	From    string    `json:"from"`
	To      []string  `json:"to"`
	Date    time.Time `json:"date"`
	Tags    []string  `json:"tags,omitempty"`
	Snippet string    `json:"snippet,omitempty"`
	Text    string    `json:"text,omitempty"`
	HTML    string    `json:"html,omitempty"`
}

type mpAddress struct {
	Name    string `json:"Name"`
	Address string `json:"Address"`
}

func (m mpAddress) String() string {
	if m.Name != "" {
		return fmt.Sprintf("%s <%s>", m.Name, m.Address)
	}
	return m.Address
}

type mpSummary struct {
	ID      string      `json:"ID"`
	From    mpAddress   `json:"From"`
	To      []mpAddress `json:"To"`
	Subject string      `json:"Subject"`
	Created time.Time   `json:"Created"`
	Date    time.Time   `json:"Date"`
	Tags    []string    `json:"Tags"`
	Snippet string      `json:"Snippet"`
	Text    string      `json:"Text"`
	HTML    string      `json:"HTML"`
}

func (m mpSummary) toMessage() MailMessage {
	out := MailMessage{ID: m.ID, Subject: m.Subject, From: m.From.String(), Date: m.Created, Tags: m.Tags, Snippet: m.Snippet, Text: m.Text, HTML: m.HTML}
	if !m.Date.IsZero() {
		out.Date = m.Date
	}
	for _, t := range m.To {
		out.To = append(out.To, t.String())
	}
	return out
}

func (a *App) mailpit(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d/api/v1/%s", a.Config.MailHTTPPort, path), rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return errs.Wrap(err, errs.NotRunning, "mail capture (Mailpit) is not running").WithHint("it runs while any site is running; start a site with `wpf start`")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errs.New(errs.NotFound, "message not found")
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return errs.New(errs.Internal, "mailpit: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(b))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// MailList lists captured emails, optionally only those sent by one site.
func (a *App) MailList(ctx context.Context, siteQuery string, limit int) ([]MailMessage, error) {
	if limit <= 0 {
		limit = 25
	}
	path := fmt.Sprintf("messages?limit=%d", limit)
	if siteQuery != "" {
		s, err := a.Site(siteQuery)
		if err != nil {
			return nil, err
		}
		path = fmt.Sprintf("search?limit=%d&query=%s", limit, url.QueryEscape(fmt.Sprintf("tag:%q", s.Name)))
	}
	var resp struct {
		Messages []mpSummary `json:"messages"`
	}
	if err := a.mailpit(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]MailMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		out = append(out, m.toMessage())
	}
	return out, nil
}

// MailRead returns one email including its text and HTML bodies. id "latest" reads the newest.
func (a *App) MailRead(ctx context.Context, id string) (*MailMessage, error) {
	if id == "" || id == "latest" {
		id = "latest"
	}
	var m mpSummary
	if err := a.mailpit(ctx, http.MethodGet, "message/"+url.PathEscape(id), nil, &m); err != nil {
		return nil, err
	}
	msg := m.toMessage()
	return &msg, nil
}

// MailClear deletes captured emails (all, or one site's).
func (a *App) MailClear(ctx context.Context, siteQuery string) error {
	if siteQuery == "" {
		return a.mailpit(ctx, http.MethodDelete, "messages", map[string]any{}, nil)
	}
	s, err := a.Site(siteQuery)
	if err != nil {
		return err
	}
	return a.mailpit(ctx, http.MethodDelete, "search?query="+url.QueryEscape(fmt.Sprintf("tag:%q", s.Name)), nil, nil)
}
