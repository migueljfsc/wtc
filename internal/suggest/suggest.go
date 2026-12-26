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

// editDistance counts the letters to add, drop or change to turn a into b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			change := diagonal
			if a[i] != b[j] {
				change++
			}
			diagonal = row[j+1]
			row[j+1] = min(change, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}
