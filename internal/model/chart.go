package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// A deploy of a chart that Flux takes from git is made of two commits: the chart's, and
// the one of the manifests with its values, which can be in another repo. Its Ref is the
// one that caused it. The payload has the chart's, and that of the manifests if the Ref
// isn't it.
type chartPayload struct {
	Chart     string `json:"chart_commit"`
	Manifests string `json:"manifests_commit"`
}

// ChartFromGit returns the commits of a chart that comes from git and of the manifests,
// "" where it isn't known.
func (e *Event) ChartFromGit() (chart, manifests string) {
	if !strings.Contains(e.Payload, `"chart_commit"`) {
		return "", ""
	}
	var p chartPayload
	if err := json.Unmarshal([]byte(e.Payload), &p); err != nil || p.Chart == "" {
		return "", "" // not a payload of ours
	}
	if e.Ref != p.Chart {
		p.Manifests = e.Ref
	}
	return p.Chart, p.Manifests
}

// CausedByChart makes the chart's commit the one that a deploy is about.
func (e *Event) CausedByChart(manifests string) error {
	chart, _ := e.ChartFromGit()
	e.Ref = chart
	if manifests == "" || manifests == chart {
		return nil
	}
	var p map[string]json.RawMessage
	err := json.Unmarshal([]byte(e.Payload), &p)
	if err == nil {
		p["manifests_commit"], err = json.Marshal(manifests)
	}
	var b []byte
	if err == nil {
		b, err = json.Marshal(p)
	}
	if err != nil {
		return fmt.Errorf("add the manifests' commit: %w", err)
	}
	e.Payload = string(b)
	return nil
}
