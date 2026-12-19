package usage

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"
)

func TestUsageErrors(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		usage   bool
		message string
		wraps   error
	}{
		{"Errorf", Errorf("bad flag %q", "-x"), true, `bad flag "-x"`, nil},
		{"Errorf wrapping", Errorf("reading %s: %w", "cfg", fs.ErrNotExist), true, "reading cfg: " + fs.ErrNotExist.Error(), fs.ErrNotExist},
		{"Wrap", Wrap(fs.ErrPermission), true, fs.ErrPermission.Error(), fs.ErrPermission},
		{"wrapped further", fmt.Errorf("cli: %w", Errorf("missing argument")), true, "cli: missing argument", nil},
		{"plain error", errors.New("boom"), false, "boom", nil},
		{"nil", nil, false, "", nil},
	}
	for _, c := range cases {
		if got := Is(c.err); got != c.usage {
			t.Errorf("%s: Is = %v, want %v", c.name, got, c.usage)
		}
		if c.err != nil && c.err.Error() != c.message {
			t.Errorf("%s: message %q, want %q", c.name, c.err.Error(), c.message)
		}
		if c.wraps != nil && !errors.Is(c.err, c.wraps) {
			t.Errorf("%s: does not unwrap to %v", c.name, c.wraps)
		}
	}
}
