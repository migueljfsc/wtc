package normalize

import (
	"cmp"
	"encoding/json"
	"strings"
	"testing"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestRedact(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantGone []string // substrings that must not survive
		wantKept []string // substrings that must survive
	}{
		{
			name:     "address for a Go MySQL driver",
			in:       `goose mysql "app:hunter2@tcp(db:3306)/shop" up, app:p@ss/w0rd@unix(/run/db.sock)/shop`,
			wantGone: []string{"hunter2", "p@ss", "w0rd"},
			wantKept: []string{"goose mysql", "@tcp(db:3306)/shop", "up", "@unix(/run/db.sock)"},
		},
		{
			name:     "password for a MySQL client",
			in:       "mysql -h db -uapp -phunter2 shop; /usr/bin/mariadb-dump -phunter3 shop; mysqldump -P 3306 shop",
			wantGone: []string{"hunter2", "hunter3"},
			wantKept: []string{"-h db -uapp -p", "mariadb-dump -p", " shop", "-P 3306"},
		},
		{
			name:     "-p of another program",
			in:       "docker run -p8080:80 web; mkdir -p/var/x",
			wantKept: []string{"-p8080:80", "-p/var/x"},
		},
		{
			name:     "password for a MySQL client in the environment",
			in:       "MYSQL_PWD=hunter2 PWD=/srv mysql shop",
			wantGone: []string{"hunter2"},
			wantKept: []string{"MYSQL_PWD=", "PWD=/srv", "mysql shop"},
		},
		{
			name:     "aws access key",
			in:       "deploy used AKIAIOSFODNN7EXAMPLE for s3",
			wantGone: []string{"AKIAIOSFODNN7EXAMPLE"},
			wantKept: []string{"deploy used", "for s3"},
		},
		{
			name:     "github classic pat",
			in:       "push with ghp_abcdefghijklmnopqrstuvwxyz0123456789",
			wantGone: []string{"ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
			wantKept: []string{"push with"},
		},
		{
			name:     "github fine-grained pat",
			in:       "creds github_pat_11ABCDEFG0123456789_abcdef rotated",
			wantGone: []string{"github_pat_11ABCDEFG0123456789_abcdef"},
			wantKept: []string{"rotated"},
		},
		{
			name:     "bearer token",
			in:       "header was Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
			wantGone: []string{"eyJhbGciOiJIUzI1NiJ9"},
			wantKept: []string{"header was"},
		},
		{
			name:     "password kv",
			in:       "hotfix: set password=hunter2 on db",
			wantGone: []string{"hunter2"},
			wantKept: []string{"hotfix", "password", "on db"},
		},
		{
			name:     "token in json payload",
			in:       `{"artifacts":["app:v1"],"token": "s3cr3t-value"}`,
			wantGone: []string{"s3cr3t-value"},
			wantKept: []string{"app:v1"},
		},
		{
			name:     "prefixed key names",
			in:       `DB_PASSWORD=hunter2 terraform apply -var db_password=hunter3 {"client_secret":"hunter4","accessToken":"hunter5"}`,
			wantGone: []string{"hunter2", "hunter3", "hunter4", "hunter5"},
			wantKept: []string{"DB_PASSWORD", "terraform apply", "client_secret", "accessToken"},
		},
		{
			name:     "flag with a separate value",
			in:       "helm upgrade api ./chart --password hunter2 --wait",
			wantGone: []string{"hunter2"},
			wantKept: []string{"helm upgrade api ./chart --password", "--wait"},
		},
		{
			name:     "quoted value with spaces",
			in:       `password: "correct horse hunter2" next`,
			wantGone: []string{"horse", "hunter2"},
			wantKept: []string{"password", "next"},
		},
		{
			name:     "json inside a json string",
			in:       `{"body":"{\"password\":\"hunter2\",\"env\":\"prod\"}"}`,
			wantGone: []string{"hunter2"},
			wantKept: []string{"prod"},
		},
		{
			name:     "other vendor tokens",
			in:       "ghs_abcdefghijklmnopqrstuvwxyz0123456789 glpat-abcdefghij1234567890 xoxb-123456789012-abcdefghijkl ASIAIOSFODNN7EXAMPLE",
			wantGone: []string{"ghs_a", "glpat-a", "xoxb-1", "ASIAIO"},
		},
		{
			name:     "credentials in a url",
			in:       "cloned https://bot:hunter2@git.example.com/acme/api.git",
			wantGone: []string{"hunter2"},
			wantKept: []string{"cloned https://", "@git.example.com/acme/api.git"},
		},
		{
			name:     "slack webhook url",
			in:       "posted to https://hooks.slack.com/services/T000/B000/XXXXXXXX today",
			wantGone: []string{"T000", "XXXXXXXX"},
			wantKept: []string{"posted to", "today"},
		},
		{
			name:     "private key block",
			in:       "key -----BEGIN RSA PRIVATE KEY-----\nMIIEabc\n-----END RSA PRIVATE KEY----- done",
			wantGone: []string{"MIIEabc"},
			wantKept: []string{"key ", " done"},
		},
		{
			name:     "words that only mention a secret",
			in:       "fix(auth): rotate the token used by secret-sync, see https://example.com/a@b",
			wantKept: []string{"fix(auth): rotate the token used by secret-sync, see https://example.com/a@b"},
		},
		{
			name:     "commit message about a component that is named after a secret",
			in:       "auth-token: fix login; PR #12 merged: client_secret: Rotate it weekly",
			wantKept: []string{"auth-token: fix login; PR #12 merged: client_secret: Rotate it weekly"},
		},
		{
			name:     "a secret beside such a word",
			in:       "auth-token: fix password=hunter2, token: fixhunter3, secret=hunter4, password: hunter5 fix, token: 'hunter6 add'",
			wantGone: []string{"hunter2", "hunter3", "hunter4", "hunter5", "hunter6"},
			wantKept: []string{"auth-token: fix password="},
		},
		{
			name:     "such a word where a value is given",
			in:       `password=update {"token":"update"} {"secret": "add"}`,
			wantGone: []string{"update", "add"},
		},
		{
			name:     "long names that look like token prefixes",
			in:       "Reconciled global-accelerator-controller-prod and glance-registry-replication-v2",
			wantKept: []string{"global-accelerator-controller-prod", "glance-registry-replication-v2"},
		},
		{
			name:     "clean text untouched",
			in:       "deploy api sha-abc1234 to prod",
			wantKept: []string{"deploy api sha-abc1234 to prod"},
		},
		{
			name: "empty",
			in:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Redact(tt.in)
			for _, s := range tt.wantGone {
				if strings.Contains(got, s) {
					t.Errorf("Redact(%q) = %q — still contains %q", tt.in, got, s)
				}
			}
			for _, s := range tt.wantKept {
				if !strings.Contains(got, s) {
					t.Errorf("Redact(%q) = %q — lost %q", tt.in, got, s)
				}
			}
			if tt.in == "" && got != "" {
				t.Errorf("Redact(\"\") = %q, want empty", got)
			}
		})
	}
}

// Payloads and facts are JSON that wtc reads back; redaction must not break it.
func TestRedactKeepsJSONValid(t *testing.T) {
	for _, in := range []string{
		`{"password":"hunter2","n":2}`,
		`{"token":"a\"hunter2","x":1}`,
		`{"api_key": 12345, "x": 1}`,
		`{"secret":null,"token":true}`,
		`{"note":"set password=hunter2","image_bumps":[{"new":"sha-abc1234"}]}`,
		`{"cmd":"deploy --token hunter2"}`,
		`{"cmd":"goose mysql \"app:hunter2@/shop\" up && mysql -p\"hunter2\" shop"}`,
		`{"cmd":"psql postgres://app:hunter2@/shop"}`,
		`{"body":"{\"password\":\"hunter2\"}"}`,
		`{"hdr":"Bearer abcdefghijkl","tokens":["a"]}`,
	} {
		got := Redact(in)
		if !json.Valid([]byte(got)) {
			t.Errorf("Redact(%s) = %s, which is not valid JSON", in, got)
		}
		if strings.Contains(got, "hunter2") {
			t.Errorf("Redact(%s) = %s, still holds the secret", in, got)
		}
		if again := Redact(got); again != got {
			t.Errorf("redacting twice changed %s to %s", got, again)
		}
	}
}

func TestRedactEventCoversLinksAndArtifacts(t *testing.T) {
	ev := &model.Event{
		URL:      "https://git.example.com/x?private_token=hunter2",
		Artifact: "https://bot:hunter2@charts.example.com/api",
	}
	RedactEvent(ev)
	if strings.Contains(ev.URL, "hunter2") || strings.Contains(ev.Artifact, "hunter2") {
		t.Errorf("url = %q, artifact = %q", ev.URL, ev.Artifact)
	}

	// An image tag is not a key/value pair: this artifact is what `wtc where` joins on.
	image := "ghcr.io/acme/auth-token:sha-abc1234"
	ev = &model.Event{Artifact: image}
	RedactEvent(ev)
	if ev.Artifact != image {
		t.Errorf("artifact = %q, want it unchanged", ev.Artifact)
	}
}

// The name of an object is no key, although a colon follows it.
func TestRedactEventKeepsObjectNames(t *testing.T) {
	for _, c := range []struct {
		source      model.Source
		title, want string
	}{
		{model.SourceFlux, "HelmRelease shop/api-token: UpgradeFailed", ""},
		{model.SourceFlux, "Kustomization flux-system/external-secret: Deployment api configured", ""},
		{model.SourceArgoCD, "Application auth-token: sync Failed", ""},
		{model.SourceFlux, "HelmRelease shop/api: password=hunter22", "HelmRelease shop/api: password=" + redacted},
		{model.SourceFlux, "HelmRelease shop/api-token: token: hunter22", "HelmRelease shop/api-token: token: " + redacted},
		{model.SourceFlux, "HelmRelease shop/ghp_" + strings.Repeat("a", 36) + ": Failed", "HelmRelease shop/" + redacted + ": Failed"},
		{model.SourceFlux, "db-password: hunter22", "db-password: " + redacted},
		{model.SourceManual, "Set shop/db-password: hunter22", "Set shop/db-password: " + redacted}, // anybody can write that
	} {
		ev := &model.Event{Source: c.source, Title: c.title}
		RedactEvent(ev)
		RedactEvent(ev)
		if want := cmp.Or(c.want, c.title); ev.Title != want {
			t.Errorf("%s: got %q, want %q", c.source, ev.Title, want)
		}
	}
}
