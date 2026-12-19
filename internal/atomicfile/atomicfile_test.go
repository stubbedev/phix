package atomicfile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const oldContent = "old"

func write(data string) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := io.WriteString(w, data)
		return err
	}
}

func TestReplaceWritesWithTheGivenMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte(oldContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Replace(path, 0o640, write("new")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "new" || info.Mode().Perm() != 0o640 {
		t.Fatalf("content %q mode %v", data, info.Mode())
	}
}

func TestWriteKeepingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte(oldContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteKeepingMode(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "new" || info.Mode().Perm() != 0o600 {
		t.Fatalf("content %q mode %v", data, info.Mode())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
	if err := WriteKeepingMode(filepath.Join(t.TempDir(), "absent"), nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("WriteKeepingMode on a missing file = %v", err)
	}
}

func TestFailedReplaceLeavesTheTargetIntact(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name   string
		target func(t *testing.T, dir string) string
		fill   func(io.Writer) error
		want   string
	}{
		{
			name:   "fill fails half way",
			target: oldFile,
			fill: func(w io.Writer) error {
				if _, err := io.WriteString(w, "half"); err != nil {
					return err
				}
				return boom
			},
			want: "boom",
		},
		{
			name: "target is a directory",
			target: func(t *testing.T, dir string) string {
				t.Helper()
				target := filepath.Join(dir, "f")
				if err := os.MkdirAll(filepath.Join(target, "child"), 0o755); err != nil {
					t.Fatal(err)
				}
				return target
			},
			fill: write("new"),
			want: "replacing",
		},
		{
			name: "directory is missing",
			target: func(_ *testing.T, dir string) string {
				return filepath.Join(dir, "missing", "f")
			},
			fill: write("new"),
			want: "writing",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			target := c.target(t, dir)
			before := snapshot(t, dir)
			err := Replace(target, 0o644, c.fill)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Replace = %v, want an error mentioning %q", err, c.want)
			}
			if after := snapshot(t, dir); after != before {
				t.Fatalf("failed Replace changed the directory:\n%s\nwant:\n%s", after, before)
			}
		})
	}
}

func oldFile(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(path)
		if d.Type().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			b.WriteString("=" + string(data))
		}
		b.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
