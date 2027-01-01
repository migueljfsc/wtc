package alertmanager

import (
	"regexp"
	"slices"
	"strings"
)

// workloads are the labels that name what an alert is about, the closest first. They are
// those of kube-state-metrics and of the rules in kubernetes-mixin.
var workloads = []struct{ label, kind string }{
	{"deployment", "Deployment"},
	{"statefulset", "StatefulSet"},
	{"daemonset", "DaemonSet"},
	{"cronjob", "CronJob"},
	{"job_name", "Job"},
	{"horizontalpodautoscaler", "HorizontalPodAutoscaler"},
}

// exporters tell of others: their own name says nothing about an alert.
var exporters = []string{"kube-state-metrics", "kubelet", "node-exporter", "cadvisor"}

var (
	// What Kubernetes adds to the name of a pod has no vowels, and neither 0, 1 nor 3.
	podSuffix = regexp.MustCompile(`^(.+?)(-\d{8,})?(-[bcdfghjklmnpqrstvwxz2456789]{7,10})?-[bcdfghjklmnpqrstvwxz2456789]{5}$`)
	ordinal   = regexp.MustCompile(`^(.+)-\d+$`) // of a StatefulSet, or the time of a CronJob
)

// subject says what an alert is about by its labels: a service, if somebody wrote that into
// their rule, and the object in Kubernetes that it names. Prometheus has a label service,
// too, for what it scraped.
func subject(l map[string]string) (service, kind, object string) {
	scraped := l["service"]
	about := func(names []string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return n != "" && strings.HasSuffix(scraped, n) })
	}
	exporter := about(exporters)
	if scraped != "" && !exporter && !about([]string{l["job"]}) {
		service = scraped
	}
	for _, w := range workloads {
		if name := l[w.label]; name != "" {
			if w.label == "job_name" {
				name = ordinal.ReplaceAllString(name, "$1")
			}
			return service, w.kind, name
		}
	}
	if name := l["workload"]; name != "" {
		kind := ""
		for _, w := range workloads {
			if w.label == l["workload_type"] {
				kind = w.kind
			}
		}
		return service, kind, name
	}
	switch pod := l["pod"]; {
	case scraped != "" && !exporter:
		return service, "Service", scraped
	case pod != "" && (scraped == "" || !strings.HasPrefix(pod, scraped)):
		name := podSuffix.ReplaceAllString(pod, "$1")
		if name == pod {
			name = ordinal.ReplaceAllString(pod, "$1")
		}
		return service, "Pod", name
	}
	return service, "", ""
}
