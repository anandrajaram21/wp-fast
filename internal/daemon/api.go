package daemon

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/errs"
	"github.com/anandrajaram21/wp-fast/internal/output"
)

var validSiteIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

func validateSiteID(id string) error {
	if !validSiteIDRe.MatchString(id) {
		return errs.New(errs.InvalidInput, "invalid site id %q", id)
	}
	return nil
}

func (d *Daemon) api() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, d.status(), nil)
	})
	mux.HandleFunc("POST /v1/sites/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := validateSiteID(id); err != nil {
			reply(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		st, err := d.startSite(ctx, id)
		reply(w, st, err)
	})
	mux.HandleFunc("POST /v1/sites/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := validateSiteID(id); err != nil {
			reply(w, nil, err)
			return
		}
		// Not the request context: a client that disconnects (Ctrl-C) must not turn a graceful
		// database shutdown into a SIGKILL.
		st, err := d.stopSite(context.Background(), id)
		reply(w, st, err)
	})
	mux.HandleFunc("POST /v1/sites/{id}/restart", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := validateSiteID(id); err != nil {
			reply(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		st, err := d.restartSite(ctx, id)
		reply(w, st, err)
	})
	mux.HandleFunc("POST /v1/reload", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.refreshRoutes()
		d.mu.Unlock()
		reply(w, map[string]bool{"ok": true}, nil)
	})
	mux.HandleFunc("POST /v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		keep := r.URL.Query().Get("keep_state") == "1"
		reply(w, map[string]bool{"ok": true}, nil)
		select {
		case d.shutdown <- keep:
		default:
		}
	})
	return mux
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		e := errs.As(err)
		status := http.StatusInternalServerError
		switch e.Code {
		case errs.NotFound:
			status = http.StatusNotFound
		case errs.InvalidInput, errs.Usage:
			status = http.StatusBadRequest
		case errs.Conflict:
			status = http.StatusConflict
		}
		w.WriteHeader(status)
		_ = output.WriteJSON(w, map[string]any{"error": e})
		return
	}
	_ = output.WriteJSON(w, v)
}
