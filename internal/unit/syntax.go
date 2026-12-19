package unit

import (
	"fmt"
	"strings"
)

const (
	continuation = `\`
	commentHash  = '#'
	commentSemi  = ';'
)

func isCommentLine(line string) bool {
	return line == "" || line[0] == commentHash || line[0] == commentSemi
}

func parseUnitFile(data string, each func(section Section, key, value string) error) error {
	var (
		section    Section
		hasSection bool
	)
	for lineNo := 1; data != ""; lineNo++ {
		var line string
		line, data, _ = strings.Cut(data, "\n")
		line = strings.TrimSpace(line)
		if isCommentLine(line) {
			continue
		}
		if line[0] == '[' {
			name, ok := strings.CutSuffix(line[1:], "]")
			if !ok {
				return fmt.Errorf("line %d: section header %q has no closing ]", lineNo, line)
			}
			section, hasSection = Section(name), true
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("line %d: %q is neither a [section], a comment nor KEY=VALUE", lineNo, line)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !hasSection {
			return fmt.Errorf("line %d: %s= comes before any [section]", lineNo, key)
		}
		start := lineNo
		if strings.HasSuffix(value, continuation) {
			value, data, lineNo = joinContinued(value, data, lineNo)
		}
		if err := each(section, key, value); err != nil {
			return fmt.Errorf("line %d: [%s] %s: %w", start, section, key, err)
		}
	}
	return nil
}

func joinContinued(first, data string, lineNo int) (string, string, int) {
	var b strings.Builder
	b.WriteString(strings.TrimSuffix(first, continuation))
	for data != "" {
		var line string
		line, data, _ = strings.Cut(data, "\n")
		lineNo++
		line = strings.TrimSpace(line)
		if line != "" && isCommentLine(line) {
			continue
		}
		b.WriteByte(' ')
		more := strings.HasSuffix(line, continuation)
		b.WriteString(strings.TrimSuffix(line, continuation))
		if !more {
			break
		}
	}
	return strings.TrimSpace(b.String()), data, lineNo
}
