package emitter

import "testing"

func FuzzMatchTopicPattern(f *testing.F) {
	f.Add([]byte{4, 0, 3, 0, 1, 0, 1})
	f.Add([]byte{1, 3})
	f.Add([]byte{3, 0, 2, 1, 0, 1})

	f.Fuzz(func(t *testing.T, data []byte) {
		pattern, subject := structuredMatchInput(data)
		got := matchParts(pattern, subject, 0, 0)
		want := matchPartsOracle(pattern, subject)
		if got != want {
			t.Fatalf("matchParts(%q, %q) = %t, want %t", pattern, subject, got, want)
		}
	})
}

func structuredMatchInput(data []byte) (pattern, subject []string) {
	if len(data) == 0 {
		return nil, nil
	}
	patternTokens := [...]string{"a", "b", singleWildcard, multiWildcard}
	subjectTokens := [...]string{"a", "b"}
	patternLen := int(data[0]) % len(data)
	for i, value := range data[1:] {
		if i < patternLen {
			pattern = append(pattern, patternTokens[int(value)%len(patternTokens)])
		} else {
			subject = append(subject, subjectTokens[int(value)%len(subjectTokens)])
		}
	}
	return pattern, subject
}
