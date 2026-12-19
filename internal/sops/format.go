package sops

import (
	"regexp"
	"strings"

	"github.com/stubbedev/phix/internal/ui"
)

const (
	syncedMessage   = "synced with new keys"
	upToDateMessage = "already up to date"
	addedMarker     = "+++"
	removedMarker   = "---"
)

var (
	sopsRecipient = regexp.MustCompile(`^\s*(` + regexp.QuoteMeta(addedMarker) + `|` + regexp.QuoteMeta(removedMarker) + `)\s*(\S+)`)
	sopsLogPrefix = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} |\[SOPS\]\s+\w+\[\d+\]\s*)`)
)

func sopsFormat(st ui.Style, line string) (string, bool) {
	ic := st.Icons()
	if m := sopsRecipient.FindStringSubmatch(line); m != nil {
		if m[1] == addedMarker {
			return st.Paint(ic.Added, ui.Green) + " " + m[2], true
		}
		return st.Paint(ic.Removed, ui.Red) + " " + m[2], true
	}
	switch {
	case strings.Contains(line, syncedMessage):
		return st.Paint(ic.Done, ui.Green) + " re-encrypted for the new recipients", true
	case strings.Contains(line, upToDateMessage):
		return st.Paint(ic.Done, ui.Green) + " " + st.Paint(upToDateMessage, ui.Faint), true
	}
	return ui.Notable(st, strings.TrimSpace(sopsLogPrefix.ReplaceAllString(line, "")))
}
