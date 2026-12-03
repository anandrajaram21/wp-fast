package fcgi

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrBadResponse is returned when the application's output is not a valid CGI response.
var ErrBadResponse = errors.New("fcgi: malformed CGI response")

// Client sends requests to a FastCGI responder such as php-fpm.
type Client struct {
	Network     string // "unix" or "tcp"
	Address     string
	DialTimeout time.Duration // defaults to 5s
}

// maxHeaderBytes caps the CGI response header block to prevent unbounded buffering.
const maxHeaderBytes = 1 << 20 // 1 MiB

// Request is a single FastCGI request.
type Request struct {
	Params    map[string]string
	Body      io.Reader // may be nil
	AbortBody func()    // optional; called on Close/cancel only while a Body.Read may still be blocked
	Stderr    io.Writer // may be nil; receives the application's stderr stream
}

// Response is the parsed CGI response. Body streams the application's output and must be
// closed; closing early aborts the request.
type Response struct {
	Status int
	Header http.Header
	Body   io.ReadCloser
}

// Do sends req and returns once the response head has been received.
func (c *Client) Do(ctx context.Context, req *Request) (*Response, error) {
	timeout := c.DialTimeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, c.Network, c.Address)
	if err != nil {
		return nil, fmt.Errorf("fcgi: dial %s: %w", c.Address, err)
	}

	x := &exchange{conn: conn, abortBody: req.AbortBody}
	x.bodyDone.Store(req.Body == nil)
	x.stopCancel = context.AfterFunc(ctx, func() {
		x.abortPendingBody()
		_ = conn.Close()
	})
	pr, pw := io.Pipe()
	x.pr = pr

	x.wg.Add(2)
	go x.write(req)
	go x.read(pw, req.Stderr)

	lr := &headLimitReader{r: pr, remaining: maxHeaderBytes}
	br := bufio.NewReaderSize(lr, 32*1024)
	mh, err := textproto.NewReader(br).ReadMIMEHeader()
	if err != nil {
		_ = x.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %w", ErrBadResponse, err)
	}
	lr.unlimited = true
	status, hdr, err := parseHead(http.Header(mh))
	if err != nil {
		_ = x.Close()
		return nil, err
	}
	x.body = br
	return &Response{Status: status, Header: hdr, Body: x}, nil
}

// headLimitReader bounds bytes read during CGI header parsing, then becomes transparent
// once headers have been parsed so buffered bytes remain intact in bufio.Reader.
type headLimitReader struct {
	r         io.Reader
	remaining int64
	unlimited bool
}

func (l *headLimitReader) Read(p []byte) (int, error) {
	if l.unlimited {
		return l.r.Read(p)
	}
	if l.remaining <= 0 {
		return 0, fmt.Errorf("%w: CGI response headers exceed %d bytes", ErrBadResponse, maxHeaderBytes)
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

// parseHead derives the HTTP status from CGI headers and strips the Status header.
func parseHead(h http.Header) (int, http.Header, error) {
	status := http.StatusOK
	if s := h.Get("Status"); s != "" {
		code, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), " ", 2)[0]))
		if err != nil || code < 200 || code > 599 {
			return 0, nil, fmt.Errorf("%w: invalid Status header %q", ErrBadResponse, s)
		}
		status = code
		h.Del("Status")
	} else if h.Get("Location") != "" {
		status = http.StatusFound
	}
	return status, h, nil
}

// exchange owns the connection for one request.
type exchange struct {
	conn       net.Conn
	pr         *io.PipeReader
	body       *bufio.Reader
	abortBody  func()
	bodyDone   atomic.Bool // set once the writer will never call Body.Read again
	stopCancel func() bool
	wg         sync.WaitGroup
	closeOnce  sync.Once
}

func (x *exchange) Read(p []byte) (int, error) { return x.body.Read(p) }

// Close tears down the connection and waits for the I/O goroutines to exit, so the
// request body is never touched after Close returns.
func (x *exchange) Close() error {
	x.closeOnce.Do(func() {
		x.stopCancel()
		x.abortPendingBody()
		_ = x.pr.Close()
		_ = x.conn.Close()
		x.wg.Wait()
	})
	return nil
}

// abortPendingBody unblocks a Body.Read that may still be in progress (a client that stalls
// mid-upload while PHP has already answered). It must not fire once the body has been fully
// read: on HTTP/1.1 the server then starts a background read on the connection, and an
// expired read deadline would cancel every later request on that keep-alive connection.
func (x *exchange) abortPendingBody() {
	if x.abortBody != nil && !x.bodyDone.Load() {
		x.abortBody()
	}
}

// write sends BEGIN_REQUEST, PARAMS and STDIN. It runs concurrently with read so a script
// that produces output before consuming its input cannot deadlock the exchange.
func (x *exchange) write(req *Request) {
	defer x.wg.Done()
	defer x.bodyDone.Store(true) // the writer never reads the body after it returns
	w := bufio.NewWriterSize(x.conn, maxContent+headerLen+8)
	connErr := writeBeginRequest(w)
	if connErr == nil {
		connErr = writeStream(w, typeParams, encodeParams(req.Params))
	}
	if connErr == nil {
		connErr = writeRecord(w, typeParams, nil)
	}
	// Flush BEGIN_REQUEST and PARAMS immediately so PHP can start before slow upload bodies arrive.
	if connErr == nil {
		connErr = w.Flush()
	}
	var bodyErr error
	if connErr == nil && req.Body != nil {
		buf := make([]byte, 32*1024)
		for connErr == nil {
			n, rerr := req.Body.Read(buf)
			if rerr != nil {
				x.bodyDone.Store(true)
			}
			if n > 0 {
				connErr = writeRecord(w, typeStdin, buf[:n])
				if connErr == nil {
					connErr = w.Flush()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				bodyErr = rerr
				break
			}
		}
	}
	if connErr == nil && bodyErr == nil {
		connErr = writeRecord(w, typeStdin, nil)
	}
	if connErr == nil && bodyErr == nil {
		_ = w.Flush()
	}
	if bodyErr != nil {
		// Client body failed before EOF: close the FastCGI socket so PHP-FPM does not
		// hang waiting for the remaining CONTENT_LENGTH bytes.
		_ = x.conn.Close()
	}
}

// read demultiplexes records until END_REQUEST.
func (x *exchange) read(pw *io.PipeWriter, stderr io.Writer) {
	defer x.wg.Done()
	r := bufio.NewReaderSize(x.conn, 64*1024)
	buf := make([]byte, maxContent+256)
	for {
		h, content, err := readRecord(r, buf)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			_ = pw.CloseWithError(fmt.Errorf("fcgi: read: %w", err))
			return
		}
		if h.RequestID != requestID {
			continue
		}
		switch h.Type {
		case typeStdout:
			if len(content) > 0 {
				if _, err := pw.Write(content); err != nil {
					return // reader closed: response abandoned
				}
			}
		case typeStderr:
			if stderr != nil && len(content) > 0 {
				_, _ = stderr.Write(content)
			}
		case typeEndRequest:
			if len(content) != 8 {
				_ = pw.CloseWithError(fmt.Errorf("%w: truncated END_REQUEST (%d bytes)", ErrBadResponse, len(content)))
				return
			}
			if content[4] != 0 {
				_ = pw.CloseWithError(fmt.Errorf("fcgi: request ended with protocol status %d (app status %d)",
					content[4], binary.BigEndian.Uint32(content[:4])))
				return
			}
			_ = pw.Close()
			return
		}
	}
}
