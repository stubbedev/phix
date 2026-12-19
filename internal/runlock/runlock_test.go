package runlock

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSecondAcquireFailsWithTheOwner(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Acquire(dir)
	var held *HeldError
	if !errors.As(err, &held) || held.Owner != strconv.Itoa(os.Getpid()) {
		t.Fatalf("second Acquire = %v, want a HeldError naming pid %d", err, os.Getpid())
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	again, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Acquire after Release: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestHeldErrorNamesTheRecordedOwner(t *testing.T) {
	cases := []struct {
		recorded string
		owner    string
		message  string
	}{
		{"4242\n", "4242", "another phix run (pid 4242) holds "},
		{"", "", "another phix run holds "},
		{"  \n", "", "another phix run holds "},
	}
	for _, c := range cases {
		dir := t.TempDir()
		lock, err := Acquire(dir)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, FileName)
		if err := os.WriteFile(path, []byte(c.recorded), filePerm); err != nil {
			t.Fatal(err)
		}
		_, err = Acquire(dir)
		var held *HeldError
		if !errors.As(err, &held) || held.Owner != c.owner || held.Path != path || err.Error() != c.message+path {
			t.Errorf("recorded %q: Acquire = %v (%+v)", c.recorded, err, held)
		}
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStaleLockIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("999999999\nleftover from a crashed run\n"), filePerm); err != nil {
		t.Fatal(err)
	}
	lock, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Acquire over a stale lock file: %v", err)
	}
	defer lock.Release()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != strconv.Itoa(os.Getpid())+"\n" {
		t.Fatalf("lock file = %q, %v; want only this pid", data, err)
	}
}

func TestAcquireReportsUnusableDirectories(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, filePerm); err != nil {
		t.Fatal(err)
	}
	lockIsDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(lockIsDir, FileName), dirPerm); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		file:      "creating the lock directory",
		lockIsDir: "opening",
	}
	for dir, want := range cases {
		if _, err := Acquire(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Acquire(%s) = %v, want an error about %q", dir, err, want)
		}
	}
}

func TestReleaseTwiceFails(t *testing.T) {
	lock, err := Acquire(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err == nil || !strings.Contains(err.Error(), "releasing") {
		t.Fatalf("second Release = %v", err)
	}
}
