package model

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"time"
)

var relPattern = regexp.MustCompile(`^(\d+)([smhdw])$`)

// ParseTimeRef accepts a relative age ("2h", "30m", "7d", "1w") or an
// absolute RFC3339 timestamp and returns the corresponding instant.
func ParseTimeRef(s string, now time.Time) (time.Time, error) {
	if m := relPattern.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return time.Time{}, err
		}
		var unit time.Duration
		switch m[2] {
		case "s":
			unit = time.Second
		case "m":
			unit = time.Minute
		case "h":
			unit = time.Hour
		case "d":
			unit = 24 * time.Hour
		case "w":
			unit = 7 * 24 * time.Hour
		}
		// Guard int64 overflow: a huge value would silently wrap into a
		// nonsense instant instead of erroring.
		if int64(n) > math.MaxInt64/int64(unit) {
			return time.Time{}, fmt.Errorf("duration %q is too large", s)
		}
		return now.Add(-time.Duration(n) * unit), nil
	}
	return ParseTS(s)
}
