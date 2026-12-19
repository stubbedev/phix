package nixlog

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/stubbedev/phix/internal/ui"
)

const (
	frameInterval   = 100 * time.Millisecond
	printRedrawWait = 30 * time.Millisecond
	drainLimit      = 256
	readBufferSize  = 64 << 10
	batchCount      = 2
	cursorUp        = "A"
)

type Config struct {
	Style     ui.Style
	Width     int
	Height    int
	Resize    <-chan ui.Size
	BuildLogs bool
	Inputs    func(drvPath string) ([]string, error)
	Estimates map[string]time.Duration
	Now       func() time.Time
}

type Renderer struct {
	w        io.Writer
	cfg      Config
	state    *State
	dec      decoder
	lines    []Line
	widths   []int
	frame    []string
	printed  bool
	notices  map[string]bool
	buf      bytes.Buffer
	firstErr error
}

func NewRenderer(w io.Writer, cfg Config) *Renderer {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	r := &Renderer{
		w:       w,
		cfg:     cfg,
		notices: make(map[string]bool),
		state:   NewState(Options{BuildLogs: cfg.BuildLogs, Live: cfg.live(), Inputs: cfg.Inputs, Estimates: cfg.Estimates}, cfg.Now()),
	}
	r.resetBuf()
	return r
}

func (c Config) live() bool { return c.Width > 0 }

func (c Config) view() View { return View{Style: c.Style, Width: c.Width, Height: c.Height} }

func (r *Renderer) Consume(in io.Reader) error {
	if !r.cfg.live() {
		return r.consumePlain(in)
	}
	return r.consumeLive(in)
}

type lineReader struct {
	br   *bufio.Reader
	long []byte
}

func newLineReader(in io.Reader) *lineReader {
	return &lineReader{br: bufio.NewReaderSize(in, readBufferSize)}
}

func (l *lineReader) next() ([]byte, error) {
	l.long = l.long[:0]
	for {
		chunk, err := l.br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			l.long = append(l.long, chunk...)
			continue
		}
		line := chunk
		if len(l.long) > 0 {
			l.long = append(l.long, chunk...)
			line = l.long
		}
		if err != nil && !errors.Is(err, io.EOF) {
			err = fmt.Errorf("reading nix log stream: %w", err)
		}
		return trimNewline(line), err
	}
}

func (l *lineReader) drained() bool { return l.br.Buffered() == 0 }

func (r *Renderer) consumePlain(in io.Reader) error {
	lr := newLineReader(in)
	for {
		line, err := lr.next()
		if len(line) > 0 || err == nil {
			r.handle(line)
		}
		if err != nil || lr.drained() {
			r.flush()
		}
		if errors.Is(err, io.EOF) {
			return r.firstErr
		}
		if err != nil {
			return err
		}
	}
}

type batch struct {
	data []byte
	ends []int
	err  error
}

func (b *batch) add(line []byte) {
	b.data = append(b.data, line...)
	b.ends = append(b.ends, len(b.data))
}

func (b *batch) reset() {
	b.data, b.ends, b.err = b.data[:0], b.ends[:0], nil
}

func readBatches(in io.Reader, full chan<- *batch, free <-chan *batch) {
	defer close(full)
	lr := newLineReader(in)
	cur := <-free
	for {
		line, err := lr.next()
		if len(line) > 0 || err == nil {
			cur.add(line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				cur.err = err
			}
			full <- cur
			return
		}
		if lr.drained() || len(cur.ends) >= drainLimit {
			full <- cur
			cur = <-free
		}
	}
}

func (r *Renderer) consumeLive(in io.Reader) error {
	full, free := make(chan *batch), make(chan *batch, batchCount)
	for range batchCount {
		free <- &batch{}
	}
	go readBatches(in, full, free)
	ticker := time.NewTicker(frameInterval)
	defer ticker.Stop()
	pending := time.NewTimer(printRedrawWait)
	pending.Stop()
	defer pending.Stop()
	armed := false
	r.buf.WriteString(ui.HideCursor)
	var readErr error
	for open := true; open; {
		select {
		case b, ok := <-full:
			if !ok {
				open = false
				break
			}
			r.handleBatch(b)
			readErr = firstError(readErr, b.err)
			b.reset()
			free <- b
			if r.printed && !armed {
				pending.Reset(printRedrawWait)
				armed = true
			}
		case <-pending.C:
			armed = false
			r.redraw()
		case size := <-r.cfg.Resize:
			r.resize(size)
			r.redraw()
		case <-ticker.C:
			r.redraw()
		}
		r.flush()
	}
	r.rewind()
	for _, line := range r.state.Summary(r.cfg.Style, r.cfg.Now()) {
		r.overwrite(line)
		r.buf.WriteByte('\n')
	}
	r.buf.WriteString(ui.ClearToEnd + ui.ShowCursor)
	r.flush()
	return firstError(readErr, r.firstErr)
}

func (r *Renderer) handleBatch(b *batch) {
	start := 0
	for _, end := range b.ends {
		r.handle(b.data[start:end])
		start = end
	}
}

func (r *Renderer) Measured() map[string]time.Duration { return r.state.Measured() }

func (r *Renderer) resize(size ui.Size) {
	if size.Width <= 0 {
		return
	}
	r.cfg.Width, r.cfg.Height = size.Width, size.Height
	r.frame = nil
}

func firstError(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

func (r *Renderer) fail(err error) {
	if r.firstErr == nil {
		r.firstErr = err
	}
}

func (r *Renderer) handle(line []byte) {
	ev, ok, err := r.dec.decode(line)
	if err != nil {
		r.fail(err)
	}
	if !ok || err != nil {
		r.print(string(line))
		return
	}
	r.lines, err = r.state.Apply(ev, r.cfg.Now(), r.lines[:0])
	if err != nil {
		r.fail(err)
	}
	for _, l := range r.lines {
		if text, ok := r.format(l); ok {
			r.print(text)
		}
	}
}

func (r *Renderer) format(l Line) (string, bool) {
	if !r.cfg.live() {
		return l.String(), true
	}
	if l.Prefix != "" {
		return r.cfg.Style.Paint(l.Prefix+linePrefixMark, ui.Blue) + " " + l.Text, true
	}
	notice, ok := ui.Notable(r.cfg.Style, ui.Strip(l.Text))
	if !ok {
		return l.Text, true
	}
	if r.notices[notice] {
		return "", false
	}
	r.notices[notice] = true
	return notice, true
}

func (r *Renderer) print(line string) {
	if !r.cfg.live() {
		r.buf.WriteString(line)
		r.buf.WriteByte('\n')
		return
	}
	r.rewind()
	r.overwrite(line)
	r.buf.WriteByte('\n')
	r.printed = true
}

func (r *Renderer) redraw() {
	lines := r.state.Frame(r.cfg.view(), r.cfg.Now())
	if len(r.widths) > 0 && slices.Equal(lines, r.frame) {
		return
	}
	r.rewind()
	for i, line := range lines {
		if i > 0 {
			r.buf.WriteByte('\n')
		}
		r.widths = append(r.widths, r.overwrite(line))
	}
	r.buf.WriteString(ui.ClearToEnd)
	r.frame = lines
	r.printed = false
}

func (r *Renderer) overwrite(line string) int {
	r.buf.WriteString(line)
	width := ui.Width(line)
	if width == 0 || width%r.cfg.Width != 0 {
		r.buf.WriteString(ui.ClearLine)
	}
	return width
}

func (r *Renderer) rewind() {
	if len(r.widths) == 0 {
		return
	}
	rows := screenRows(r.widths, r.cfg.Width)
	r.buf.WriteByte('\r')
	if rows > 1 {
		var n [20]byte
		r.buf.WriteString(ui.CSI)
		r.buf.Write(strconv.AppendInt(n[:0], int64(rows-1), 10))
		r.buf.WriteString(cursorUp)
	}
	r.widths = r.widths[:0]
}

func screenRows(widths []int, termWidth int) int {
	rows := 0
	for _, w := range widths {
		rows += max(1, (w+termWidth-1)/termWidth)
	}
	return rows
}

func (r *Renderer) syncHead() string {
	if r.cfg.live() {
		return ui.SyncStart
	}
	return ""
}

func (r *Renderer) resetBuf() {
	r.buf.Reset()
	r.buf.WriteString(r.syncHead())
}

func (r *Renderer) flush() {
	if r.buf.Len() == len(r.syncHead()) {
		return
	}
	if r.cfg.live() {
		r.buf.WriteString(ui.SyncEnd)
	}
	if _, err := r.w.Write(r.buf.Bytes()); err != nil {
		r.fail(fmt.Errorf("writing build progress: %w", err))
	}
	r.resetBuf()
}

func trimNewline(line []byte) []byte {
	if n := len(line); n > 0 && line[n-1] == '\n' {
		return line[:n-1]
	}
	return line
}
