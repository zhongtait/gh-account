package utils

import "strings"

// SuggestCandidate finds the closest string in candidates within an edit distance of 2.
// Returns empty string if no good match is found.
func SuggestCandidate(input string, candidates []string) string {
	input = strings.ToLower(strings.TrimSpace(input))
	if input == "" || len(candidates) == 0 {
		return ""
	}

	bestDistance := 3
	var bestMatch string

	for _, cand := range candidates {
		candLower := strings.ToLower(strings.TrimSpace(cand))
		if candLower == input {
			continue
		}
		dist := levenshteinDistance(input, candLower)
		if dist < bestDistance {
			bestDistance = dist
			bestMatch = cand
		}
	}

	return bestMatch
}

func levenshteinDistance(s, t string) int {
	left, right := []rune(s), []rune(t)
	if len(left) > len(right) {
		left, right = right, left
	}

	previous := make([]int, len(left)+1)
	current := make([]int, len(left)+1)
	for i := range previous {
		previous[i] = i
	}
	for i, rightRune := range right {
		current[0] = i + 1
		for j, leftRune := range left {
			cost := 0
			if leftRune != rightRune {
				cost = 1
			}
			current[j+1] = min(
				previous[j+1]+1,
				min(
					current[j]+1,
					previous[j]+cost,
				),
			)
		}
		previous, current = current, previous
	}
	return previous[len(left)]
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
