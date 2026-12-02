package fcgi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"strings"
	"testing"
	"time"
)

// decodeParams is the inverse of encodeParams, used to verify the wire encoding.
func decodeParams(t *testing.T, b []byte) map[string]string {
	t.Helper()
	readLen := func() int {
		if b[0]&0x80 == 0 {
			n := int(b[0])
			b = b[1:]
			return n
		}
		n := int(binary.BigEndian.Uint32(b) &^ (1 << 31))
		b = b[4:]
		return n
	}
	out := map[string]string{}
	for len(b) > 0 {
		kl, vl := readLen(), readLen()
		out[string(b[:kl])] = string(b[kl : kl+vl])
		b = b[kl+vl:]
	}
	return out
}

func TestEncodeParams(t *testing.T) {
	in := map[string]string{
		"SHORT":                  "v",
		strings.Repeat("K", 200): "x",
		"LONG":                   strings.Repeat("v", 70000),
		"EMPTY":                  "",
		strings.Repeat("k", 127): strings.Repeat("v", 127),
		strings.Repeat("k2", 64): strings.Repeat("v", 128),
	}
	got := decodeParams(t, encodeParams(in))
	if len(got) != len(in) {
		t.Fatalf("got %d params, want %d", len(got), len(in))
	}
	for k, v := range in {
		if got[k] != v {
			t.Errorf("param %.10q: got len %d, want len %d", k, len(got[k]), len(v))
		}
	}
}

func TestWriteRecordPadding(t *testing.T) {
	var buf bytes.Buffer
	if err := writeRecord(&buf, typeStdin, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != headerLen+8 {
		t.Fatalf("record length %d, want %d", buf.Len(), headerLen+8)
	}
	if pad := buf.Bytes()[6]; pad != 5 {
		t.Fatalf("padding %d, want 5", pad)
	}
}

// listen starts a TCP listener (unix socket paths under t.TempDir can exceed macOS limits).
func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func client(ln net.Listener) *Client {
	return &Client{Network: "tcp", Address: ln.Addr().String()}
}

// rawServer runs a hand-written responder: it reads one request, then calls respond.
func rawServer(t *testing.T, respond func(params map[string]string, stdin []byte, w *bufio.Writer)) net.Listener {
	t.Helper()
	ln := listen(t)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				r := bufio.NewReader(conn)
				var params, stdin []byte
				for done := false; !done; {
					h, content, err := readRecord(r, nil)
					if err != nil {
						return
					}
					switch h.Type {
					case typeParams:
						params = append(params, content...)
					case typeStdin:
						stdin = append(stdin, content...)
						done = len(content) == 0
					}
				}
				w := bufio.NewWriter(conn)
				respond(decodeParams(t, params), stdin, w)
				_ = w.Flush()
			}()
		}
	}()
	return ln
}

func endRequest(w io.Writer, protocolStatus byte) {
	body := make([]byte, 8)
	body[4] = protocolStatus
	_ = writeRecord(w, typeEndRequest, body)
}

func TestDoAgainstStdlibServer(t *testing.T) {
	ln := listen(t)
	go func() {
		_ = fcgi.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			env := fcgi.ProcessEnv(r)
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("X-Script", env["SCRIPT_FILENAME"])
			w.Header().Set("X-Long", r.Header.Get("X-Long"))
			w.Header().Add("Set-Cookie", "a=1")
			w.Header().Add("Set-Cookie", "b=2")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write(body)
		}))
	}()

	long := strings.Repeat("L", 300)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 20000) // 320KB, spans many records
	resp, err := client(ln).Do(context.Background(), &Request{
		Params: map[string]string{
			"REQUEST_METHOD":  "POST",
			"SCRIPT_FILENAME": "/srv/index.php",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"REQUEST_URI":     "/x",
			"CONTENT_LENGTH":  fmt.Sprint(len(payload)),
			"HTTP_X_LONG":     long,
		},
		Body: bytes.NewReader(payload),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != http.StatusNotFound {
		t.Errorf("status %d, want 404", resp.Status)
	}
	if resp.Header.Get("Status") != "" {
		t.Error("Status header should be stripped")
	}
	if resp.Header.Get("X-Script") != "/srv/index.php" {
		t.Errorf("SCRIPT_FILENAME not delivered: %q", resp.Header.Get("X-Script"))
	}
	if resp.Header.Get("X-Long") != long {
		t.Error("long param value not delivered intact")
	}
	if c := resp.Header.Values("Set-Cookie"); len(c) != 2 {
		t.Errorf("Set-Cookie values %v, want 2", c)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("body roundtrip mismatch: got %d bytes, want %d", len(got), len(payload))
	}
}

func TestLocationImpliesFound(t *testing.T) {
	ln := rawServer(t, func(_ map[string]string, _ []byte, w *bufio.Writer) {
		_ = writeStream(w, typeStdout, []byte("Location: /wp-admin/\r\n\r\n"))
		endRequest(w, 0)
	})
	resp, err := client(ln).Do(context.Background(), &Request{Params: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Status != http.StatusFound || resp.Header.Get("Location") != "/wp-admin/" {
		t.Fatalf("got %d %v", resp.Status, resp.Header)
	}
}

func TestStderrAndStreaming(t *testing.T) {
	ln := rawServer(t, func(_ map[string]string, stdin []byte, w *bufio.Writer) {
		_ = writeStream(w, typeStderr, []byte("PHP Warning: oops\n"))
		_ = writeStream(w, typeStdout, []byte("Content-Type: text/plain\n\nhello "))
		_ = writeStream(w, typeStdout, stdin)
		endRequest(w, 0)
	})
	var stderr bytes.Buffer
	resp, err := client(ln).Do(context.Background(), &Request{Params: map[string]string{}, Body: strings.NewReader("world"), Stderr: &stderr})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello world" {
		t.Errorf("body %q", body)
	}
	if resp.Header.Get("Content-Type") != "text/plain" {
		t.Errorf("content-type %q", resp.Header.Get("Content-Type"))
	}
	if stderr.String() != "PHP Warning: oops\n" {
		t.Errorf("stderr %q", stderr.String())
	}
}

func TestTruncatedHead(t *testing.T) {
	ln := rawServer(t, func(_ map[string]string, _ []byte, w *bufio.Writer) {
		_ = writeStream(w, typeStdout, []byte("Content-Type: text/html\r\n"))
		endRequest(w, 0)
	})
	_, err := client(ln).Do(context.Background(), &Request{Params: map[string]string{}})
	if !errors.Is(err, ErrBadResponse) {
		t.Fatalf("err = %v, want ErrBadResponse", err)
	}
}

func TestProtocolStatusError(t *testing.T) {
	ln := rawServer(t, func(_ map[string]string, _ []byte, w *bufio.Writer) {
		_ = writeStream(w, typeStdout, []byte("Content-Type: text/html\r\n\r\npartial"))
		endRequest(w, 2) // FCGI_OVERLOADED
	})
	resp, err := client(ln).Do(context.Background(), &Request{Params: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.ReadAll(resp.Body); err == nil || !strings.Contains(err.Error(), "protocol status 2") {
		t.Fatalf("err = %v, want protocol status error", err)
	}
}

func TestContextCancel(t *testing.T) {
	ln := listen(t)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.Copy(io.Discard, conn) // never answer
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := client(ln).Do(ctx, &Request{Params: map[string]string{}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("cancellation took too long")
	}
}

func TestDialError(t *testing.T) {
	c := &Client{Network: "unix", Address: "/nonexistent/php.sock"}
	if _, err := c.Do(context.Background(), &Request{}); err == nil {
		t.Fatal("expected dial error")
	}
}
