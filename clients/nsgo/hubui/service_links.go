package hubui

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/base/textview"
)

var servicePattern = regexp.MustCompile("(?i)(?:https?://)?(?:localhost|127\\.0\\.0\\.1|\\[::1\\]):[0-9]{1,5}(?:[/#?][^\\s<>\"`，。；、）】]*)?")

func serviceBoundary(r rune) bool {
	return r == 0 || strings.ContainsRune(" \t\n\r(:=\"'`<（【：，。", r)
}
func serviceInlines(value string) []textview.Inline {
	var out []textview.Inline
	last := 0
	for _, match := range servicePattern.FindAllStringIndex(value, -1) {
		i, j := match[0], match[1]
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(value[:i])
			if !serviceBoundary(r) {
				continue
			}
		}
		if j < len(value) {
			r, _ := utf8.DecodeRuneInString(value[j:])
			if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '@' || r == '-' {
				continue
			}
		}
		raw := strings.TrimRight(value[i:j], ".,;:!?>'\"")
		for strings.HasSuffix(raw, ")") && strings.Count(raw, ")") > strings.Count(raw, "(") {
			raw = strings.TrimSuffix(raw, ")")
		}
		u, err := webpreview.Parse(raw)
		if err != nil {
			continue
		}
		if i > last {
			out = append(out, textview.Text{Text: value[last:i]})
		}
		out = append(out, serviceTextLink(u.String(), raw, false))
		last = i + len(raw)
	}
	if out != nil && last < len(value) {
		out = append(out, textview.Text{Text: value[last:]})
	}
	return out
}

func serviceTextLink(href, label string, code bool) textview.Link {
	if messageWebURL(label) {
		href = label
	}
	return textview.Link{URL: href, Content: []textview.Inline{textview.Custom{Name: "message-link", Text: label, Data: messageLink{href: href, code: code}}}}
}
