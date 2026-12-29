package github

import "testing"

func TestAPIAddress(t *testing.T) {
	for base, want := range map[string]string{
		"":                                 "https://api.github.com",
		"https://github.com":               "https://api.github.com",
		"https://www.github.com/":          "https://api.github.com",
		"https://api.github.com":           "https://api.github.com",
		"https://git.acme.example":         "https://git.acme.example/api/v3",
		"https://git.acme.example/":        "https://git.acme.example/api/v3",
		"https://git.acme.example/api/v3/": "https://git.acme.example/api/v3",
		"http://localhost:3000":            "http://localhost:3000/api/v3",
		"https://acme.ghe.com":             "https://api.acme.ghe.com",
		"https://api.acme.ghe.com/":        "https://api.acme.ghe.com",
		"https://notghe.com":               "https://notghe.com/api/v3",
	} {
		if got := APIAddress(base); got != want {
			t.Errorf("%q: %q, want %q", base, got, want)
		}
	}
}
