package router

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"sync"
	"time"
)

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func isComparable(v any) bool { return reflect.TypeOf(v).Comparable() }

// recorder captures the status and size of a response for the access log.
type recorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (r *recorder) WriteHeader(code int) {
	if code >= 100 && code < 200 {
		r.ResponseWriter.WriteHeader(code)
		return
	}
	if r.wroteHeader {
		return
	}
	r.status, r.wroteHeader = code, true
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(p []byte) (int, error) {
	r.wroteHeader = true
	n, err := r.ResponseWriter.Write(p)
	r.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach Flush/Hijack on the underlying writer.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// writeAccessLog writes one line in the combined log format.
func writeAccessLog(w io.Writer, r *http.Request, rec *recorder, start time.Time) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ref, ua := redactURI(r.Referer()), r.UserAgent()
	if ref == "" {
		ref = "-"
	}
	if ua == "" {
		ua = "-"
	}
	_, _ = fmt.Fprintf(w, "%s - - [%s] %q %d %d %q %q %dms\n",
		host, start.Format("02/Jan/2006:15:04:05 -0700"),
		r.Method+" "+redactURI(requestURI(r))+" "+r.Proto, rec.status, rec.bytes, ref, ua,
		time.Since(start).Milliseconds())
}

var loginTokenRe = regexp.MustCompile(`(wpf_login=)[^&#\s]+`)

// redactURI hides one-time login tokens so they never land in log files.
func redactURI(uri string) string { return loginTokenRe.ReplaceAllString(uri, "${1}REDACTED") }
