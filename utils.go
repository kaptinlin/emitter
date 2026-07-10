package emitter

import "strings"

const (
	singleWildcard = "*"
	multiWildcard  = "**"
)

// isValidTopicName reports whether s satisfies the topic grammar.
//
//	topic    := segment ('.' segment)*
//	segment  := name | wildcard
//	name     := [a-zA-Z0-9_-]+
//	wildcard := '*' | '**'
func isValidTopicName(s string) bool {
	if s == "" {
		return false
	}
	for seg := range strings.SplitSeq(s, ".") {
		if !isValidSegment(seg) {
			return false
		}
	}
	return true
}

func isValidSegment(s string) bool {
	if s == singleWildcard || s == multiWildcard {
		return true
	}
	if s == "" {
		return false
	}
	for i := range len(s) {
		if !isNameByte(s[i]) {
			return false
		}
	}
	return true
}

func isNameByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z':
	case b >= 'A' && b <= 'Z':
	case b >= '0' && b <= '9':
	case b == '_' || b == '-':
	default:
		return false
	}
	return true
}

// hasWildcard reports whether pattern contains a wildcard segment.
// Cheaper than splitting; a literal '*' character can only appear as a
// wildcard segment under the topic grammar.
func hasWildcard(pattern string) bool {
	return strings.Contains(pattern, "*")
}

// matchParts reports whether sp matches pattern parts pp from indices p, s.
// '*' matches exactly one segment; '**' matches zero or more segments.
func matchParts(pp, sp []string, p, s int) bool {
	globstar, retrySubject := -1, -1
	for s < len(sp) {
		switch {
		case p < len(pp) && pp[p] == multiWildcard:
			globstar, retrySubject = p, s
			p++
		case p < len(pp) && (pp[p] == singleWildcard || pp[p] == sp[s]):
			p++
			s++
		case globstar >= 0:
			retrySubject++
			s = retrySubject
			p = globstar + 1
		default:
			return false
		}
	}
	for p < len(pp) && pp[p] == multiWildcard {
		p++
	}
	return p == len(pp)
}
