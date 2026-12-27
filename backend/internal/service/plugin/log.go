package plugin

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const maxLogBytes = 1 << 20

func (s *Service) logPath(id domain.PluginID) string { return filepath.Join(s.runDir(id), "log.txt") }

// logFile keeps a plugin's last one to two megabytes of output.
type logFile struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
}

func openLog(path string) (*logFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, errors.Errorf("open plugin log: %w", err)
	}
	l := &logFile{path: path}
	err := l.open()
	return l, err
}

func (l *logFile) open() error {
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Errorf("open plugin log: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return errors.Errorf("open plugin log: %w", err)
	}
	l.file, l.size = file, info.Size()
	return nil
}

// Write never fails: a full disk must not stop the plugin.
func (l *logFile) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > maxLogBytes {
		_ = l.file.Close()
		_ = os.Rename(l.path, l.path+".old")
		_ = l.open()
	}
	n, _ := l.file.Write(data)
	l.size += int64(n)
	return len(data), nil
}

func (l *logFile) note(format string, args ...any) {
	_, _ = fmt.Fprintf(l, "[%s] %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func (l *logFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Close()
}

// Logs returns the last lines a plugin printed.
func (s *Service) Logs(_ context.Context, id domain.PluginID, lines int) (string, error) {
	if _, err := s.find(id); err != nil {
		return "", err
	}
	var all []byte
	for _, path := range []string{s.logPath(id) + ".old", s.logPath(id)} {
		data, err := os.ReadFile(path) //nolint:gosec // The path is built from a checked plugin id.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", errors.Errorf("read plugin log: %w", err)
		}
		all = append(all, data...)
	}
	split := bytes.SplitAfter(all, []byte{'\n'})
	if len(split) > lines+1 {
		split = split[len(split)-lines-1:]
	}
	return strings.ToValidUTF8(string(bytes.Join(split, nil)), "\uFFFD"), nil
}
