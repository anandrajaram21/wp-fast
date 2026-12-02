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

// Request is a single FastCGI request.
type Request struct {
	Params map[string]string
	Body   io.Reader // may be nil
	Stderr io.Writer // may be nil; receives the application's stderr stream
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

	x := &exchange{conn: conn}
	x.stopCancel = context.AfterFunc(ctx, func() { _ = conn.Close() })
	pr, pw := io.Pipe()
	x.pr = pr

	x.wg.Add(2)
	go x.write(req)
	go x.read(pw, req.Stderr)

	br := bufio.NewReaderSize(pr, 32*1024)
	mh, err := textproto.NewReader(br).ReadMIMEHeader()
	if err != nil {
		_ = x.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: %w", ErrBadResponse, err)
	}
	status, hdr, err := parseHead(http.Header(mh))
	if err != nil {
		_ = x.Close()
		return nil, err
	}
	x.body = br
	return &Response{Status: status, Header: hdr, Body: x}, nil
}

// parseHead derives the HTTP status from CGI headers and strips the Status header.
func parseHead(h http.Header) (int, http.Header, error) {
	status := http.StatusOK
	if s := h.Get("Status"); s != "" {
		code, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), " ", 2)[0]))
		if err != nil || code < 100 || code > 999 {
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
		_ = x.pr.Close()
		_ = x.conn.Close()
		x.wg.Wait()
	})
	return nil
}

// write sends BEGIN_REQUEST, PARAMS and STDIN. It runs concurrently with read so a script
// that produces output before consuming its input cannot deadlock the exchange.
func (x *exchange) write(req *Request) {
	defer x.wg.Done()
	w := bufio.NewWriterSize(x.conn, maxContent+headerLen+8)
	err := writeBeginRequest(w)
	if err == nil {
		err = writeStream(w, typeParams, encodeParams(req.Params))
	}
	if err == nil {
		err = writeRecord(w, typeParams, nil)
	}
	if err == nil && req.Body != nil {
		buf := make([]byte, 32*1024)
		for err == nil {
			n, rerr := req.Body.Read(buf)
			if n > 0 {
				err = writeRecord(w, typeStdin, buf[:n])
				if err == nil {
					err = w.Flush()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil && err == nil {
				err = rerr
			}
		}
	}
	if err == nil {
		err = writeRecord(w, typeStdin, nil)
	}
	if err == nil {
		err = w.Flush()
	}
	if err != nil {
		// The server may legitimately finish (and close) before reading all input; the
		// reader reports any real failure. Closing unblocks it if the server hangs.
		var opErr *net.OpError
		if !errors.As(err, &opErr) {
			_ = x.conn.Close()
		}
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
			if len(content) >= 5 && content[4] != 0 {
				_ = pw.CloseWithError(fmt.Errorf("fcgi: request ended with protocol status %d (app status %d)",
					content[4], binary.BigEndian.Uint32(content[:4])))
				return
			}
			_ = pw.Close()
			return
		}
	}
}
