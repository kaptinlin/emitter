package emitter

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsValidTopicName(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		topic   string
		isValid bool
	}{
		{"single segment", "user", true},
		{"two segments", "user.created", true},
		{"alnum and underscore", "user_v2.created_at", true},
		{"hyphen allowed", "user-service.event-type", true},
		{"digits allowed", "user.v2.event42", true},
		{"single wildcard segment", "user.*", true},
		{"multi wildcard segment", "user.**", true},
		{"interior single wildcard", "user.*.created", true},
		{"interior multi wildcard", "user.**.created", true},
		{"just wildcards", "**", true},

		{"empty string", "", false},
		{"trailing dot", "user.", false},
		{"leading dot", ".user", false},
		{"double dot", "user..created", false},
		{"space in segment", "user .created", false},
		{"slash in segment", "user/created", false},
		{"unicode in segment", "用户.created", false},
		{"three stars", "user.***", false},
		{"star mixed in segment", "user.fo*o", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.isValid, isValidTopicName(tc.topic))
		})
	}
}

func TestHasWildcard(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		want    bool
	}{
		{"literal topic", "user.created", false},
		{"single wildcard", "user.*", true},
		{"multi wildcard", "**", true},
		{"interior multi wildcard", "a.**.b", true},
		{"many literal segments", "a.b.c", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, hasWildcard(tc.pattern))
		})
	}
}

func matchTopicPattern(pattern, subject string) bool {
	pp := splitTopic(pattern)
	sp := splitTopic(subject)
	return matchParts(pp, sp, 0, 0)
}

func splitTopic(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func TestMatchTopicPattern(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		pattern string
		subject string
		want    bool
	}{
		{"exact match", "user.created", "user.created", true},
		{"exact mismatch", "user.created", "user.deleted", false},
		{"single wildcard one segment", "user.*", "user.created", true},
		{"single wildcard wrong arity", "user.*", "user.created.v2", false},
		{"single wildcard at start", "*.created", "user.created", true},
		{"interior single wildcard", "user.*.v2", "user.created.v2", true},
		{"multi wildcard tail empty", "user.**", "user", true},
		{"multi wildcard tail one", "user.**", "user.created", true},
		{"multi wildcard tail many", "user.**", "user.a.b.c", true},
		{"multi wildcard tail mismatch prefix", "user.**", "admin.a.b.c", false},
		{"multi wildcard interior", "user.**.v2", "user.v2", true},
		{"multi wildcard interior with span", "user.**.v2", "user.a.b.v2", true},
		{"multi wildcard interior mismatch after span", "user.**.v2", "user.a.b.v3", false},
		{"adjacent multi wildcards match suffix", "a.**.**.z", "a.b.c.z", true},
		{"adjacent multi wildcards match empty middle", "a.**.**.z", "a.z", true},
		{"adjacent multi wildcards mismatch suffix", "a.**.**.z", "a.b.c.y", false},
		{"leading and trailing multi wildcards", "**.a.**", "x.y.a.z", true},
		{"leading and trailing multi wildcards mismatch", "**.a.**", "x.y.z", false},
		{"repeated interior multi wildcards", "a.**.b.**.c", "a.x.b.y.z.c", true},
		{"repeated interior multi wildcards mismatch", "a.**.b.**.c", "a.x.b.y.z.d", false},
		{"multi wildcard alone matches all", "**", "anything.goes.here", true},
		{"multi wildcard alone matches single", "**", "x", true},
		{"single wildcard does not match zero", "user.*.v2", "user.v2", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, matchTopicPattern(tc.pattern, tc.subject))
		})
	}
}

func TestMatchPartsAgainstOracle(t *testing.T) {
	t.Parallel()

	patterns := tokenSequences([]string{"a", "b", singleWildcard, multiWildcard}, 4)
	subjects := tokenSequences([]string{"a", "b"}, 4)
	for _, pattern := range patterns {
		for _, subject := range subjects {
			got := matchParts(pattern, subject, 0, 0)
			want := matchPartsOracle(pattern, subject)
			if got != want {
				t.Fatalf("matchParts(%q, %q) = %t, want %t", pattern, subject, got, want)
			}
		}
	}
}

func TestMatchPartsHandlesLargeAdversarialMiss(t *testing.T) {
	t.Parallel()

	pattern, subject := adversarialMatchInput(10_000)
	require.False(t, matchParts(pattern, subject, 0, 0))
}

func adversarialMatchInput(size int) (pattern, subject []string) {
	pattern = make([]string, 0, size*2+1)
	subject = make([]string, 0, size+1)
	for range size {
		pattern = append(pattern, multiWildcard, "a")
		subject = append(subject, "a")
	}
	pattern = append(pattern, "z")
	subject = append(subject, "y")
	return pattern, subject
}

func longSuffixMatchInput(size int) (pattern, subject []string) {
	pattern = make([]string, 1, size+2)
	pattern[0] = multiWildcard
	for range size {
		pattern = append(pattern, "a")
	}
	pattern = append(pattern, "z")
	subject = make([]string, size*2)
	for i := range subject {
		subject[i] = "a"
	}
	subject[len(subject)-1] = "y"
	return pattern, subject
}

func tokenSequences(tokens []string, maxLen int) [][]string {
	capacity, levelSize := 1, 1
	for range maxLen {
		levelSize *= len(tokens)
		capacity += levelSize
	}
	sequences := make([][]string, 1, capacity)
	frontier := [][]string{nil}
	for range maxLen {
		next := make([][]string, 0, len(frontier)*len(tokens))
		for _, prefix := range frontier {
			for _, token := range tokens {
				sequence := append(append([]string(nil), prefix...), token)
				sequences = append(sequences, sequence)
				next = append(next, sequence)
			}
		}
		frontier = next
	}
	return sequences
}

func matchPartsOracle(pattern, subject []string) bool {
	dp := make([][]bool, len(pattern)+1)
	for i := range dp {
		dp[i] = make([]bool, len(subject)+1)
	}
	dp[len(pattern)][len(subject)] = true

	for p := len(pattern) - 1; p >= 0; p-- {
		for s := len(subject); s >= 0; s-- {
			switch pattern[p] {
			case multiWildcard:
				dp[p][s] = dp[p+1][s] || s < len(subject) && dp[p][s+1]
			case singleWildcard:
				dp[p][s] = s < len(subject) && dp[p+1][s+1]
			default:
				dp[p][s] = s < len(subject) && pattern[p] == subject[s] && dp[p+1][s+1]
			}
		}
	}
	return dp[0][0]
}
