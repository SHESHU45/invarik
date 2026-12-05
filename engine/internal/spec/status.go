package spec

import (
	"fmt"
	"regexp"
	"strings"
)

var statusPart = regexp.MustCompile(`^([1-5]xx|[1-5][0-9][0-9])$`)

// ParseStatusSet parses "2xx", "200" or a comma-separated list of those.
func ParseStatusSet(s string) (StatusSet, error) {
	var out StatusSet
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(strings.ToLower(p))
		if !statusPart.MatchString(p) {
			return nil, fmt.Errorf("invalid status %q (use e.g. \"2xx\", \"200\", \"200,201\")", s)
		}
		out = append(out, p)
	}
	return out, nil
}

// Match reports whether an HTTP status code is accepted. An empty set accepts any 2xx.
func (s StatusSet) Match(code int) bool {
	if len(s) == 0 {
		return code >= 200 && code < 300
	}
	c := fmt.Sprintf("%03d", code)
	for _, p := range s {
		if p == c || (strings.HasSuffix(p, "xx") && p[0] == c[0]) {
			return true
		}
	}
	return false
}
