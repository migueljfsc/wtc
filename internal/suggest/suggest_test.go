package suggest

import "testing"

func TestNearest(t *testing.T) {
	envs := []string{"dev", "old", "prod", "staging"}
	for typed, want := range map[string]string{
		"pord": "prod", "prdo": "prod", "PROD": "prod", "stag": "staging", "stagign": "staging", "olf": "old", "de": "dev", "qa": "", "production": "",
	} {
		if got := Nearest(typed, envs); got != want {
			t.Errorf("%q: %q, want %q", typed, got, want)
		}
	}
}
