// Package fcgi implements a minimal FastCGI client for talking to php-fpm.
//
// Each request uses its own connection (no FCGI_KEEP_CONN): dialing a unix socket is
// cheap, and it keeps the client free of connection-state bugs.
package fcgi

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
)

const (
	version1 = 1

	typeBeginRequest = 1
	typeEndRequest   = 3
	typeParams       = 4
	typeStdin        = 5
	typeStdout       = 6
	typeStderr       = 7

	roleResponder = 1

	// maxContent is the largest content length a single record can carry.
	maxContent = 65535
	headerLen  = 8

	// requestID is constant because each connection carries exactly one request.
	requestID = 1
)

type header struct {
	Version       uint8
	Type          uint8
	RequestID     uint16
	ContentLength uint16
	PaddingLength uint8
	Reserved      uint8
}

// writeRecord writes one record with content padded to an 8-byte boundary.
func writeRecord(w io.Writer, typ uint8, content []byte) error {
	if len(content) > maxContent {
		return fmt.Errorf("fcgi: record content too large (%d bytes)", len(content))
	}
	pad := (8 - len(content)%8) % 8
	var hdr [headerLen]byte
	hdr[0] = version1
	hdr[1] = typ
	binary.BigEndian.PutUint16(hdr[2:], requestID)
	binary.BigEndian.PutUint16(hdr[4:], uint16(len(content))) //nolint:gosec // G115: len(content) <= maxContent (65535)
	hdr[6] = uint8(pad)                                       //nolint:gosec // G115: pad is in 0..7
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(content); err != nil {
		return err
	}
	if pad > 0 {
		var zero [8]byte
		if _, err := w.Write(zero[:pad]); err != nil {
			return err
		}
	}
	return nil
}

// writeStream writes data as a sequence of records of the given type. It does not write
// the terminating empty record.
func writeStream(w io.Writer, typ uint8, data []byte) error {
	for len(data) > 0 {
		n := min(len(data), maxContent)
		if err := writeRecord(w, typ, data[:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func writeBeginRequest(w io.Writer) error {
	var body [8]byte
	binary.BigEndian.PutUint16(body[0:], roleResponder)
	// body[2] = flags: 0, the server closes the connection after the request.
	return writeRecord(w, typeBeginRequest, body[:])
}

// encodeParams encodes name-value pairs using FastCGI's variable-length encoding.
func encodeParams(params map[string]string) []byte {
	size := 0
	for k, v := range params {
		size += len(k) + len(v) + 8
	}
	buf := make([]byte, 0, size)
	for k, v := range params {
		buf = appendLength(buf, len(k))
		buf = appendLength(buf, len(v))
		buf = append(buf, k...)
		buf = append(buf, v...)
	}
	return buf
}

func appendLength(buf []byte, n int) []byte {
	if n < 128 {
		return append(buf, byte(n&0x7f)) //nolint:gosec // G115: 0 <= n < 128
	}
	return binary.BigEndian.AppendUint32(buf, uint32(n&0x7fffffff)|1<<31) //nolint:gosec // G115: masked to 31-bit FastCGI length
}

// readRecord reads one record, returning its header and content (padding discarded).
// The returned content aliases buf when it fits.
func readRecord(r *bufio.Reader, buf []byte) (header, []byte, error) {
	var raw [headerLen]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return header{}, nil, err
	}
	h := header{
		Version:       raw[0],
		Type:          raw[1],
		RequestID:     binary.BigEndian.Uint16(raw[2:]),
		ContentLength: binary.BigEndian.Uint16(raw[4:]),
		PaddingLength: raw[6],
	}
	if h.Version != version1 {
		return h, nil, fmt.Errorf("fcgi: unsupported protocol version %d", h.Version)
	}
	n := int(h.ContentLength) + int(h.PaddingLength)
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	buf = buf[:n]
	if _, err := io.ReadFull(r, buf); err != nil {
		return h, nil, err
	}
	return h, buf[:h.ContentLength], nil
}
