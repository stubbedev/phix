package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/stubbedev/phix/internal/proc"
)

type LineFormat func(st Style, line string) (string, bool)

const failedWord = "failed"

func Notable(st Style, line string) (string, bool) {
	switch {
	case hasPrefixFold(line, WarningLabel):
		return st.Paint(st.Icons().Warn, Bold, Yellow) + " " + strings.TrimSpace(line[len(WarningLabel):]), true
	case hasPrefixFold(line, ErrorLabel):
		return st.Paint(st.Icons().Failed, Bold, Red) + " " + strings.TrimSpace(line[len(ErrorLabel):]), true
	case containsFold(line, failedWord):
		return st.Paint(line, Red), true
	}
	return "", false
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func containsFold(s, word string) bool {
	for i := 0; i+len(word) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(word)], word) {
			return true
		}
	}
	return false
}

func Verbosity(format LineFormat, verbose bool) LineFormat {
	if !verbose {
		return format
	}
	return func(st Style, line string) (string, bool) {
		if out, ok := format(st, line); ok {
			return out, true
		}
		return st.Paint(line, Faint), true
	}
}

type Gutter struct {
	w       io.Writer
	st      Style
	bar     string
	format  LineFormat
	partial []byte
	out     bytes.Buffer
	shown   map[string]bool
	hidden  []string
}

func (p Printer) Gutter(format LineFormat) *Gutter {
	return &Gutter{w: p.W, st: p.Style, bar: gutterBar(p.Style), format: format, shown: make(map[string]bool)}
}

func (g *Gutter) Write(b []byte) (int, error) {
	g.partial = append(g.partial, b...)
	rest := g.partial
	for {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			break
		}
		g.line(rest[:i])
		rest = rest[i+1:]
	}
	g.partial = append(g.partial[:0], rest...)
	if err := g.flush(); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (g *Gutter) Close() error {
	if len(g.partial) > 0 {
		g.line(g.partial)
		g.partial = nil
	}
	return g.flush()
}

func (g *Gutter) ShowHidden() error {
	if len(g.hidden) == 0 {
		return nil
	}
	g.emit(g.st.Paint(hiddenHeader, Bold))
	for _, line := range g.hidden {
		g.emit(g.st.Paint(line, Faint))
	}
	g.hidden = nil
	return g.flush()
}

const hiddenHeader = "output:"

func (g *Gutter) line(b []byte) {
	raw := Strip(string(bytes.TrimRight(b, "\r")))
	out, ok := g.format(g.st, strings.TrimSpace(raw))
	if !ok {
		g.hidden = append(g.hidden, raw)
		return
	}
	if g.shown[out] {
		return
	}
	g.shown[out] = true
	g.emit(out)
}

func (g *Gutter) emit(text string) {
	g.out.WriteString(g.bar)
	g.out.WriteString(text)
	g.out.WriteByte('\n')
}

const gutterGlyph = "│"

func gutterBar(st Style) string { return st.Paint(gutterGlyph, Gray) + " " }

func (p Printer) Detail(text string) { fmt.Fprintln(p.W, gutterBar(p.Style)+text) }

func (g *Gutter) flush() error {
	if g.out.Len() == 0 {
		return nil
	}
	_, err := g.w.Write(g.out.Bytes())
	g.out.Reset()
	if err != nil {
		return fmt.Errorf("writing command output: %w", err)
	}
	return nil
}

func (c Console) RunIndented(ctx context.Context, cmd proc.Cmd, format LineFormat) error {
	g := c.Log().Gutter(format)
	cmd.Stdout, cmd.Stderr = g, g
	runErr := proc.Run(ctx, cmd)
	closeErr := g.Close()
	if runErr != nil {
		closeErr = errors.Join(closeErr, g.ShowHidden())
	}
	return errors.Join(runErr, closeErr)
}
