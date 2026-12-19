package nixmcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/stubbedev/phix/internal/ui"
)

const (
	maxFileSize    = 1024 * 1024
	binarySniffLen = 8192
)

func (s *Server) withinStore(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		resolved = filepath.Clean(path)
	}
	return strings.HasPrefix(resolved, s.storeDir)
}

func (s *Server) outsideStore() error {
	return fail(codeSecurity, "Invalid path: must stay within "+s.storeDir)
}

type fileEntry struct {
	name    string
	size    int64
	hasSize bool
}

type dirListing struct {
	dirs  []string
	files []fileEntry
}

func scanDirectory(target string) (dirListing, error) {
	entries, err := os.ReadDir(target)
	if err != nil {
		return dirListing{}, err
	}
	var l dirListing
	for _, e := range entries {
		if e.IsDir() {
			l.dirs = append(l.dirs, e.Name())
			continue
		}
		info, err := e.Info()
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			info, err = os.Stat(filepath.Join(target, e.Name()))
		}
		switch {
		case err != nil:
			l.files = append(l.files, fileEntry{name: e.Name()})
		case info.IsDir():
			l.dirs = append(l.dirs, e.Name())
		default:
			l.files = append(l.files, fileEntry{name: e.Name(), size: info.Size(), hasSize: true})
		}
	}
	return l, nil
}

func listDirectory(target, display string, limit int) (string, error) {
	info, err := os.Stat(target)
	if err != nil {
		return "", fail(codeNotFound, "Path not found: "+display)
	}
	if !info.IsDir() {
		return "", fail(codeNotDirectory, "Not a directory: "+display)
	}
	l, err := scanDirectory(target)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return "", failWith(codePermission, "Permission denied: "+display, err)
		}
		return "", failWith(codeOSError, "Cannot list directory", err)
	}
	total := len(l.dirs) + len(l.files)
	if total == 0 {
		return fmt.Sprintf("Directory '%s' is empty.", display), nil
	}
	dirs := l.dirs[:min(len(l.dirs), limit)]
	files := l.files[:min(len(l.files), limit-len(dirs))]
	header := fmt.Sprintf("Contents of %s (%d dirs, %d files):", display, len(l.dirs), len(l.files))
	if shown := len(dirs) + len(files); shown < total {
		header += fmt.Sprintf(" showing %d of %d", shown, total)
	}
	lines := make([]string, 0, 2+len(dirs)+len(files))
	lines = append(lines, header, "")
	for _, d := range dirs {
		lines = append(lines, "  "+d+"/")
	}
	for _, f := range files {
		if f.hasSize {
			lines = append(lines, "  "+f.name+" ("+ui.Bytes(f.size)+")")
		} else {
			lines = append(lines, "  "+f.name)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func readTextFile(target, display string, limit int) (string, error) {
	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return "", failWith(codePermission, "Permission denied: "+display, err)
		}
		return "", fail(codeNotFound, "File not found: "+display)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", failWith(codeOSError, "Cannot read file", err)
	}
	if info.IsDir() {
		return "", fail(codeIsDirectory, fmt.Sprintf("'%s' is a directory. Use type='%s' to list contents.", display, storeLs))
	}
	size := ui.Bytes(info.Size())
	if info.Size() > maxFileSize {
		return "", fail(codeFileTooLarge, fmt.Sprintf("File too large: %s (max %s)", size, ui.Bytes(maxFileSize)))
	}
	br := bufio.NewReaderSize(f, binarySniffLen)
	head, err := br.Peek(binarySniffLen)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", readError(display, err)
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return "", fail(codeBinaryFile, fmt.Sprintf("Binary file detected: %s (%s)", display, size))
	}
	shown, total, err := readLines(br, limit)
	if err != nil {
		return "", readError(display, err)
	}
	lines := make([]string, 0, 5+len(shown))
	lines = append(lines, "File: "+display, "Size: "+size, "")
	if total > limit {
		lines = append(lines, fmt.Sprintf("(Showing %d of %d lines)", limit, total), "")
	}
	return strings.Join(append(lines, shown...), "\n"), nil
}

func readError(display string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return failWith(codePermission, "Permission denied: "+display, err)
	}
	return failWith(codeOSError, "Cannot read file", err)
}

func readLines(r io.Reader, limit int) (shown []string, total int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxFileSize+1)
	shown = make([]string, 0, min(limit, 1024))
	for sc.Scan() {
		if total < limit {
			shown = append(shown, sc.Text())
		}
		total++
	}
	return shown, total, sc.Err()
}

type storeCmd struct {
	op    storeOp
	path  string
	limit int
}

func (c storeCmd) run(_ context.Context, s *Server, _ rootLister) (string, error) {
	target := strings.TrimSpace(c.path)
	switch {
	case target == "":
		return "", fail(codeInvalidPath, "Store path required (e.g., '"+s.storeDir+"<hash>-<name>')")
	case !strings.HasPrefix(target, "/"):
		return "", fail(codeInvalidPath, fmt.Sprintf("Absolute store path required, got %q", c.path))
	case !s.withinStore(target):
		return "", fail(codeInvalidPath, fmt.Sprintf("Invalid store path: must stay within %s, got %q", s.storeDir, c.path))
	}
	if c.op == storeLs {
		return listDirectory(target, target, c.limit)
	}
	return readTextFile(target, target, c.limit)
}
