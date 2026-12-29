package wrap

import (
	"os/user"
	"testing"
)

func TestActor(t *testing.T) {
	alice := &user.User{Uid: "501", Username: "alice"}
	root := &user.User{Uid: "0", Username: "root"}
	github := map[string]string{"CI": "true", "GITHUB_ACTIONS": "true", "GITHUB_ACTOR": "bob", "GITHUB_TRIGGERING_ACTOR": "carol", "GITHUB_EVENT_NAME": "push"}
	gitlab := map[string]string{"CI": "true", "GITLAB_CI": "true", "GITLAB_USER_LOGIN": "dave", "CI_PIPELINE_SOURCE": "web"}
	with := func(env map[string]string, more ...string) map[string]string {
		out := map[string]string{}
		for k, v := range env {
			out[k] = v
		}
		for i := 0; i < len(more); i += 2 {
			out[more[i]] = more[i+1]
		}
		return out
	}

	for name, tt := range map[string]struct {
		env   map[string]string
		login *user.User // nil when it isn't known
		want  string
	}{
		"on a laptop":                       {nil, alice, "alice"},
		"with sudo":                         {map[string]string{"SUDO_USER": "alice"}, root, "alice"},
		"with sudo as another user":         {map[string]string{"SUDO_USER": "alice"}, &user.User{Uid: "7", Username: "deploy"}, "alice"},
		"root says nothing":                 {nil, root, ""},
		"root that became root":             {map[string]string{"SUDO_USER": "root"}, root, ""},
		"a machine that doesn't know":       {nil, nil, ""},
		"GitHub, run again by another user": {github, alice, "carol"},
		"Gitea":                             {with(github, "GITHUB_TRIGGERING_ACTOR", ""), alice, "bob"},
		"GitHub on a schedule":              {with(github, "GITHUB_EVENT_NAME", "schedule"), alice, ""},
		"GitLab":                            {gitlab, alice, "dave"},
		"GitLab on a schedule":              {with(gitlab, "CI_PIPELINE_SOURCE", "schedule"), alice, ""},
		"another CI":                        {map[string]string{"CI": "true"}, alice, ""},
		"a shell that says it is no CI":     {map[string]string{"CI": "false"}, alice, "alice"},
	} {
		t.Run(name, func(t *testing.T) {
			env := func(k string) string { return tt.env[k] }
			login := func() (*user.User, error) {
				if tt.login == nil {
					return nil, user.UnknownUserIdError(501)
				}
				return tt.login, nil
			}
			if got := actor(env, false, login); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			// The user of an image is nobody in particular, but a pipeline knows better.
			inContainer := tt.want
			if tt.env["CI"] != "true" {
				inContainer = ""
			}
			if got := actor(env, true, login); got != inContainer {
				t.Errorf("in a container: got %q, want %q", got, inContainer)
			}
		})
	}
}

func TestActorInAPod(t *testing.T) {
	for _, name := range []string{"CI", "GITHUB_ACTIONS", "GITLAB_CI"} {
		t.Setenv(name, "")
	}
	t.Setenv("SUDO_USER", "alice")
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	if got := Actor(); got != "" {
		t.Errorf("got %q", got)
	}
}
