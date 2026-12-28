// Package suggest finds what somebody meant to type.
package suggest

import "strings"

// Nearest returns the candidate that s is probably a typo or a start of, or "".
func Nearest(s string, candidates []string) string {
	s = strings.ToLower(s)
	best, bestDistance := "", min(3, len(s)/2+1) // a short name may differ in one letter
	for _, c := range candidates {
		lower := strings.ToLower(c)
		d := editDistance(s, lower)
		if len(s) >= 3 && strings.HasPrefix(lower, s) {
			d = min(d, 1)
		}
		if d < bestDistance {
			best, bestDistance = c, d
		}
	}
	return best
}

// editDistance counts the letters to add, drop, change or swap with the next one to turn
// a into b.
func editDistance(a, b string) int {
	var before []int // the row before the last one
	last := make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := range len(a) {
		row := make([]int, len(b)+1)
		row[0] = i + 1
		for j := range len(b) {
			change := last[j]
			if a[i] != b[j] {
				change++
			}
			row[j+1] = min(change, last[j+1]+1, row[j]+1)
			if i > 0 && j > 0 && a[i] == b[j-1] && a[i-1] == b[j] {
				row[j+1] = min(row[j+1], before[j-1]+1)
			}
		}
		before, last = last, row
	}
	return last[len(b)]
}
