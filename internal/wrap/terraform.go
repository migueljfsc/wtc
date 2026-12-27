package wrap

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// tfLog gathers from the output of terraform or tofu how much it changed. Everything else
// that is in there, such as the plan and the outputs, is forgotten right away.
type tfLog struct {
	mu       sync.Mutex
	total    *tfCounts // from the end of a run that worked
	so       tfCounts  // of each resource when it was done
	canceled bool      // somebody didn't want the plan
}

type tfCounts struct {
	add, change, remove int
	others              []string // "1 imported"
}

var (
	// Terraform calls the format of this line important, since HCP Terraform reads it, too.
	// With -json it is the message of an entry.
	tfEnd = regexp.MustCompile(`^(?:Apply|Destroy) complete! Resources: (.*)`)
	// tfCount is one of the numbers in it.
	tfCount    = regexp.MustCompile(`(\d+) ([a-z]+)`)
	tfDone     = regexp.MustCompile(`^\S+: (Creation|Modifications|Destruction) complete after `)
	tfCanceled = regexp.MustCompile(`^(?:Apply|Destroy) cancelled`)
)

func (l *tfLog) read(line string) {
	var entry struct {
		Message string `json:"@message"`
	}
	if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &entry) == nil {
		line = entry.Message
	}
	line = colors.ReplaceAllString(line, "")
	l.mu.Lock()
	defer l.mu.Unlock()
	if m := tfEnd.FindStringSubmatch(line); m != nil {
		l.total = &tfCounts{}
		for _, c := range tfCount.FindAllStringSubmatch(m[1], -1) {
			l.total.count(c[1], c[2])
		}
		return
	}
	if m := tfDone.FindStringSubmatch(line); m != nil {
		l.so.count("1", map[string]string{"Creation": "added", "Modifications": "changed", "Destruction": "destroyed"}[m[1]])
	}
	l.canceled = l.canceled || tfCanceled.MatchString(line)
}

func (c *tfCounts) count(number, what string) {
	n, err := strconv.Atoi(number)
	switch {
	case err != nil || n == 0:
	case what == "added":
		c.add += n
	case what == "changed":
		c.change += n
	case what == "destroyed":
		c.remove += n
	default:
		c.others = append(c.others, number+" "+what)
	}
}

func (c *tfCounts) none() bool { return c.add+c.change+c.remove+len(c.others) == 0 }

// result sums up a run, or says why it changed nothing. Of one that failed it tells what
// had been changed until then, which isn't what the plan said.
func (l *tfLog) result() (counts *tfCounts, nothing string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.canceled:
		return nil, "cancelled"
	case l.total != nil && l.total.none():
		return nil, "nothing to do"
	case l.total != nil:
		return l.total, ""
	case l.so.none():
		return nil, "" // it didn't say
	default:
		return &l.so, ""
	}
}

func (c *tfCounts) String() string {
	return "(" + strings.Join(append([]string{fmt.Sprintf("+%d ~%d -%d", c.add, c.change, c.remove)}, c.others...), ", ") + ")"
}
