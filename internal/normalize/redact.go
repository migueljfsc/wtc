// Package normalize hosts the normalization pipeline: the env/service/cluster
// inference rules engine, tag→sha extraction, and the redaction pass that
// scrubs secrets from raw payloads before storage.
package normalize

import (
	"regexp"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

const redacted = "[REDACTED]"

// tokenPatterns match secrets by their own shape, whatever surrounds them.
var tokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),                                           // AWS access key id
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),                                          // GitHub tokens (personal, OAuth, app, refresh)
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),                                        // GitHub fine-grained PAT
	regexp.MustCompile(`\bgl(?:pat|oas|dt|rt|cbt|ptt|ft|imt|agent|soat|ffct)-[A-Za-z0-9_-]{20,}`), // GitLab tokens
	regexp.MustCompile(`\bxox[a-z]-[A-Za-z0-9-]{10,}`),                                            // Slack tokens
	regexp.MustCompile(`https://hooks\.slack\.com/[^\s"'\\<>|]+`),                                 // Slack webhook URLs carry their own access
	regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`), // Authorization header values
}

// urlUserinfo matches the credentials in scheme://user:password@host.
var urlUserinfo = regexp.MustCompile(`(://)[^\s/@"'\\:]*:[^\s/@"'\\]+(@)`)

var (
	// goDSN matches the password in user:password@tcp(host)/db, the address that Go
	// programs take for MySQL. Up to the last @, since the password can have one.
	goDSN = regexp.MustCompile(`([^\s"'\\:]:)[^\s"'\\]+(@(?:(?:tcp|unix)\w*\(|/))`)
	// mysqlFlag matches the password in mysql -psecret.
	mysqlFlag = regexp.MustCompile(`(\b(?:mysql|mariadb)[\w-]*(?:\s+[^\s;|&]+)*?\s-p\\?["']?)[^\s"'\\]+`)
)

// secretKey is a key name that ends in a secret word: password, DB_PASSWORD,
// clientSecret, aws_secret_access_key.
const secretKey = `[\w.-]*(?:password|passwd|mysql_pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)`

var (
	// kvPattern matches key=value and key: value, quoted or not, including JSON
	// and JSON escaped inside a JSON string. Groups: key, separator, value.
	kvPattern = regexp.MustCompile(`(?i)(` + secretKey + `)\b(\\?["']?\s*[:=]\s*)` +
		`("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\\?["']?[^\s"'\\]+)`)
	// flagPattern matches --password value. Groups: flag and space, value.
	flagPattern = regexp.MustCompile(`(?i)(--?` + secretKey + `\s+)([^\s"'\\-][^\s"'\\]*)`)
)

// commitVerbs are the words that a commit message begins with. In "auth-token: fix login" the
// key is the part of the code that the commit is about, and none of these is a secret.
var commitVerbs = map[string]bool{
	"add": true, "allow": true, "bump": true, "change": true, "disable": true, "drop": true,
	"enable": true, "fix": true, "handle": true, "improve": true, "move": true, "refactor": true,
	"remove": true, "rename": true, "replace": true, "revert": true, "rotate": true,
	"support": true, "update": true, "upgrade": true, "use": true,
}

// Redact scrubs secrets from s per the deny-list. Key names stay, so operators
// can see what was cut, and valid JSON stays valid.
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = redactTokens(s)
	s = kvPattern.ReplaceAllStringFunc(s, func(match string) string {
		m := kvPattern.FindStringSubmatch(match)
		if m[2] == ": " && commitVerbs[strings.ToLower(m[3])] {
			return match
		}
		return m[1] + m[2] + redactValue(m[2], m[3])
	})
	s = mysqlFlag.ReplaceAllString(s, "${1}"+redacted)
	return flagPattern.ReplaceAllString(s, "${1}"+redacted)
}

// redactTokens scrubs only what is recognizable on its own, for fields where
// "name:value" is ordinary, like an image reference.
func redactTokens(s string) string {
	for _, p := range tokenPatterns {
		s = p.ReplaceAllString(s, redacted)
	}
	s = urlUserinfo.ReplaceAllString(s, "${1}"+redacted+"${2}")
	return goDSN.ReplaceAllString(s, "${1}"+redacted+"${2}")
}

// redactValue replaces a value but keeps the quotes around it.
func redactValue(separator, value string) string {
	body := strings.TrimLeft(value, `\"'`)
	open := value[:len(value)-len(body)]
	if open == `"` || open == `'` {
		if len(value) > 1 && strings.HasSuffix(value, open) {
			return open + redacted + open
		}
		return open + redacted
	}
	if open != "" { // JSON inside a JSON string; its closing quote isn't part of the match
		return open + redacted
	}
	if !strings.HasPrefix(separator, `"`) {
		return redacted
	}
	// A quoted key with a bare value is a JSON number, literal, list or object.
	scalar := value
	if i := strings.IndexAny(value, ",}]"); i >= 0 {
		scalar = value[:i]
	}
	switch {
	case scalar == "null", scalar == "true", scalar == "false", strings.IndexAny(value, "[{") == 0:
		return value
	default:
		return `"` + redacted + `"` + value[len(scalar):]
	}
}

// aboutObject matches how the title of an entry from a GitOps engine begins, such as
// "HelmRelease shop/api-token: ". No other source gets to use the names of these.
var aboutObject = regexp.MustCompile(`^[A-Z]\w* [\w./-]+: `)

// redactTitle is Redact, except that the name of an object is no key.
func redactTitle(source model.Source, title string) string {
	var object string
	if source == model.SourceFlux || source == model.SourceArgoCD {
		object = aboutObject.FindString(title)
	}
	return redactTokens(object) + Redact(title[len(object):])
}

// RedactEvent scrubs the fields that can carry free-form or raw-payload text.
// Must run before Store.Ingest on every ingest path.
func RedactEvent(ev *model.Event) {
	ev.Title = redactTitle(ev.Source, ev.Title)
	ev.Payload = Redact(ev.Payload)
	ev.Facts = Redact(ev.Facts)
	ev.URL = Redact(ev.URL)
	ev.Artifact = redactTokens(ev.Artifact)
}
