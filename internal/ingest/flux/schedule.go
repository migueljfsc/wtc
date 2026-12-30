package flux

import (
	"regexp"
	"strings"
	"time"
)

// Schedule is what an event about a Kustomization says about its next run. The others report
// nothing unless they change something, so their silence doesn't tell anything.
type Schedule struct {
	Cluster string
	Object  string        // Kustomization/<namespace>/<name>
	Every   time.Duration // 0 = it doesn't say, as after a failure
	Ended   bool          // it was deleted
	Gone    string        // how the key of the entry begins that says so
	Deleted []string      // other Kustomizations that it had applied
}

// nextRun is how kustomize-controller ends its message about a reconcile that worked.
var nextRun = regexp.MustCompile(`, next run in ([0-9a-z.]+)$`)

// ScheduleOf reads it from an event, nil if that is about something else.
func ScheduleOf(fe *Event) *Schedule {
	obj := fe.InvolvedObject
	if obj.Kind != "Kustomization" {
		return nil
	}
	s := &Schedule{
		Cluster: fe.Metadata["cluster"],
		Object:  obj.Kind + "/" + obj.Namespace + "/" + obj.Name,
		Ended:   fe.deleted(),
		Gone:    fe.goneKey(),
	}
	if m := nextRun.FindStringSubmatch(fe.Message); m != nil {
		s.Every, _ = time.ParseDuration(m[1])
	}
	for _, c := range changesIn(fe.Message) {
		if c.Kind == obj.Kind && c.Action == "deleted" {
			s.Deleted = append(s.Deleted, c.Kind+"/"+c.Namespace+"/"+c.Name)
		}
	}
	return s
}

// deleted reports whether kustomize-controller says that it deletes the Kustomization.
func (fe *Event) deleted() bool {
	return fe.InvolvedObject.Kind == "Kustomization" && fe.InvolvedObject.UID != "" && fe.Severity == "info" &&
		fe.Reason != "Progressing" && pruned.MatchString(strings.TrimSpace(fe.Message))
}

// goneKey is how the key of the entry begins that says that this very Kustomization was
// deleted. Another one with the same name has another uid.
func (fe *Event) goneKey() string {
	obj := fe.InvolvedObject
	if obj.UID == "" {
		return ""
	}
	return Key(fe.Metadata["cluster"], obj.Kind, obj.Namespace, obj.Name) + "deleted:" + obj.UID
}
