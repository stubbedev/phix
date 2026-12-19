package ui

import (
	"bytes"
	"fmt"
	"io"
)

const columnGap = "  "

type Table struct {
	Header []string
	Rows   [][]string
}

func (t Table) Render(w io.Writer, s Style) error {
	widths := make([]int, len(t.Header))
	for i, h := range t.Header {
		widths[i] = Width(h)
	}
	for r, row := range t.Rows {
		if len(row) != len(t.Header) {
			return fmt.Errorf("rendering a table: row %d has %d cells, want %d", r, len(row), len(t.Header))
		}
		for i, cell := range row {
			widths[i] = max(widths[i], Width(cell))
		}
	}
	header := make([]string, len(t.Header))
	for i, h := range t.Header {
		header[i] = s.Paint(h, Bold)
	}
	out := appendRow(nil, header, widths)
	for _, row := range t.Rows {
		out = appendRow(out, row, widths)
	}
	if _, err := w.Write(out); err != nil {
		return fmt.Errorf("rendering a table: %w", err)
	}
	return nil
}

func appendRow(out []byte, cells []string, widths []int) []byte {
	last := len(cells) - 1
	for i, cell := range cells {
		out = append(out, cell...)
		if i == last {
			break
		}
		for range widths[i] - Width(cell) {
			out = append(out, ' ')
		}
		out = append(out, columnGap...)
	}
	return append(bytes.TrimRight(out, " "), '\n')
}
