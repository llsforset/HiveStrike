package evolution

import (
	"fmt"
	"strings"
)

func GenerateContextualWordlist(entities []string, years []int) []string {
	if len(years) == 0 {
		years = []int{2026, 2027, 2025}
	}
	seps := []string{"@", "!", "_", "#", ""}
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, raw := range entities {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		title := e
		if len(e) > 1 {
			title = strings.ToUpper(e[:1]) + strings.ToLower(e[1:])
		}
		variants := []string{e, strings.ToLower(e), title}
		for _, v := range variants {
			for _, y := range years {
				for _, sep := range seps {
					add(fmt.Sprintf("%s%s%d", v, sep, y))
				}
			}
			add(v + "123")
			add(v + "@123")
			add(v + "!@#")
		}
	}
	return out
}
