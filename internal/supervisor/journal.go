package supervisor

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/stubbedev/phix/internal/unit"
)

const (
	maxLogSize     = 1 << 20
	maxLineLength  = 16 << 10
	initialBatch   = 4 << 10
	maxBatch       = 32 << 10
	subscriberSlot = 256
	timeLayout     = "2006-01-02T15:04:05.000Z07:00"
	logSuffix      = ".log"
	rotatedSuffix  = ".1"
	logMode        = 0o600
)

type logFile struct {
	path  string
	file  *os.File
	size  int64
	users int
}

type journal struct {
	dir   string
	now   func() time.Time
	mu    sync.Mutex
	files map[string]*logFile
	subs  map[string]map[chan string]struct{}
}

func newJournal(dir string, now func() time.Time) *journal {
	return &journal{dir: dir, now: now, files: map[string]*logFile{}, subs: map[string]map[chan string]struct{}{}}
}

func logPath(dir, name string) string { return filepath.Join(dir, name+logSuffix) }

func (j *journal) acquire(name string) (*logFile, error) {
	if lf := j.files[name]; lf != nil {
		lf.users++
		return lf, nil
	}
	lf := &logFile{path: logPath(j.dir, name), users: 1}
	if err := lf.open(); err != nil {
		return nil, err
	}
	j.files[name] = lf
	return lf, nil
}

func (j *journal) release(name string, lf *logFile) error {
	lf.users--
	if lf.users > 0 {
		return nil
	}
	delete(j.files, name)
	if err := lf.file.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", lf.path, err)
	}
	return nil
}

func (lf *logFile) open() error {
	f, err := os.OpenFile(lf.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, logMode)
	if err != nil {
		return fmt.Errorf("opening %s: %w", lf.path, err)
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Join(fmt.Errorf("checking %s: %w", lf.path, err), f.Close())
	}
	lf.file, lf.size = f, info.Size()
	return nil
}

func (lf *logFile) write(data []byte) error {
	if lf.size > maxLogSize {
		if err := lf.file.Close(); err != nil {
			return fmt.Errorf("closing %s: %w", lf.path, err)
		}
		if err := os.Rename(lf.path, lf.path+rotatedSuffix); err != nil {
			return fmt.Errorf("rotating %s: %w", lf.path, err)
		}
		if err := lf.open(); err != nil {
			return err
		}
	}
	n, err := lf.file.Write(data)
	lf.size += int64(n)
	if err != nil {
		return fmt.Errorf("writing %s: %w", lf.path, err)
	}
	return nil
}

func (j *journal) appendLine(buf []byte, text []byte) []byte {
	buf = j.now().UTC().AppendFormat(buf, timeLayout)
	buf = append(buf, ' ')
	buf = append(buf, text...)
	return append(buf, '\n')
}

func (j *journal) publish(name string, lines []byte) {
	subs := j.subs[name]
	if len(subs) == 0 {
		return
	}
	for line := range bytes.Lines(lines) {
		text := string(line[:len(line)-1])
		for ch := range subs {
			select {
			case ch <- text:
			default:
				j.unsubscribe(name, ch)
			}
		}
	}
}

func (j *journal) unsubscribe(name string, ch chan string) {
	subs := j.subs[name]
	if _, ok := subs[ch]; !ok {
		return
	}
	delete(subs, ch)
	close(ch)
	if len(subs) == 0 {
		delete(j.subs, name)
	}
}

func (j *journal) flush(name string, lf *logFile, batch []byte) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := lf.write(batch); err != nil {
		return err
	}
	j.publish(name, batch)
	return nil
}

func (j *journal) Append(name, text string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	lf, err := j.acquire(name)
	if err != nil {
		return err
	}
	line := j.appendLine(nil, []byte(text))
	werr := lf.write(line)
	if werr == nil {
		j.publish(name, line)
	}
	return errors.Join(werr, j.release(name, lf))
}

func (j *journal) Pump(name string, r io.Reader, report func(error)) {
	j.mu.Lock()
	lf, err := j.acquire(name)
	j.mu.Unlock()
	if err != nil {
		report(err)
		return
	}
	defer func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		if err := j.release(name, lf); err != nil {
			report(err)
		}
	}()
	br := bufio.NewReaderSize(r, maxLineLength)
	batch := make([]byte, 0, initialBatch)
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			batch = j.appendLine(batch, bytes.TrimRight(chunk, "\r\n"))
		}
		if len(batch) > 0 && (err != nil && !errors.Is(err, bufio.ErrBufferFull) || br.Buffered() == 0 || len(batch) >= maxBatch) {
			if ferr := j.flush(name, lf, batch); ferr != nil {
				report(ferr)
			}
			batch = batch[:0]
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
			report(fmt.Errorf("reading the output of %s: %w", name, err))
		}
		if err != nil {
			return
		}
	}
}

func LogName(units []string) (string, error) {
	if len(units) == 0 {
		return SupervisorLog, nil
	}
	n, err := unit.ParseServiceArg(units[0])
	if err != nil {
		return "", err
	}
	return n.String(), nil
}

func ReadLog(l Layout, name string, n int) ([]string, error) {
	return tail(logPath(l.LogDir(), name), n)
}

func tail(path string, n int) ([]string, error) {
	var lines []string
	for _, p := range []string{path, path + rotatedSuffix} {
		if n >= 0 && len(lines) >= n {
			break
		}
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", p, err)
		}
		for end := len(data); end > 0 && (n < 0 || len(lines) < n); {
			start := bytes.LastIndexByte(data[:end-1], '\n') + 1
			if line := bytes.TrimSuffix(data[start:end], []byte{'\n'}); len(line) > 0 {
				lines = append(lines, string(line))
			}
			end = start
		}
	}
	slices.Reverse(lines)
	return lines, nil
}

func (j *journal) Follow(name string, n int) ([]string, <-chan string, func(), error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	lines, err := tail(logPath(j.dir, name), n)
	if err != nil {
		return nil, nil, nil, err
	}
	ch := make(chan string, subscriberSlot)
	if j.subs[name] == nil {
		j.subs[name] = map[chan string]struct{}{}
	}
	j.subs[name][ch] = struct{}{}
	cancel := func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		j.unsubscribe(name, ch)
	}
	return lines, ch, cancel, nil
}
