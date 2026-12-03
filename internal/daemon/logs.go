package daemon

import (
	"io"
	"os"
	"path/filepath"
	"sync"
)

// logFiles keeps per-site web log files open while a site runs.
type logFiles struct {
	mu    sync.Mutex
	files map[string][2]*os.File
}

func newLogFiles() *logFiles { return &logFiles{files: map[string][2]*os.File{}} }

func (l *logFiles) open(id, access, errorLog string) (io.Writer, io.Writer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f, ok := l.files[id]; ok {
		return f[0], f[1]
	}
	a, b := openAppend(access), openAppend(errorLog)
	if a == nil || b == nil {
		if a != nil {
			_ = a.Close()
		}
		if b != nil {
			_ = b.Close()
		}
		return nil, nil
	}
	l.files[id] = [2]*os.File{a, b}
	return a, b
}

func openAppend(p string) *os.File {
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil
	}
	return f
}

func (l *logFiles) close(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f, ok := l.files[id]; ok {
		_ = f[0].Close()
		_ = f[1].Close()
		delete(l.files, id)
	}
}

func (l *logFiles) closeAll() {
	l.mu.Lock()
	ids := make([]string, 0, len(l.files))
	for id := range l.files {
		ids = append(ids, id)
	}
	l.mu.Unlock()
	for _, id := range ids {
		l.close(id)
	}
}
