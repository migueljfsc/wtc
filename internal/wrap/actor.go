package wrap

import (
	"cmp"
	"os"
	"os/user"
	"slices"
)

// Actor is who runs the command, as far as the machine knows: whoever started the pipeline,
// or who is logged in. It is "" when that is nobody in particular.
func Actor() string {
	container := slices.ContainsFunc([]string{"/.dockerenv", "/run/.containerenv"}, func(mark string) bool { // Docker, Podman
		_, err := os.Stat(mark)
		return err == nil
	})
	return actor(os.Getenv, container || os.Getenv("KUBERNETES_SERVICE_HOST") != "", user.Current)
}

func actor(env func(string) string, container bool, login func() (*user.User, error)) string {
	switch {
	// Both name somebody for a schedule, too, such as who changed it last.
	case env("GITHUB_ACTIONS") == "true": // Gitea and Forgejo set these as well
		if env("GITHUB_EVENT_NAME") == "schedule" {
			return ""
		}
		return cmp.Or(env("GITHUB_TRIGGERING_ACTOR"), env("GITHUB_ACTOR"))
	case env("GITLAB_CI") == "true":
		if env("CI_PIPELINE_SOURCE") == "schedule" {
			return ""
		}
		return env("GITLAB_USER_LOGIN")
	}
	if ci := env("CI"); container || ci != "" && ci != "false" {
		return "" // the login is that of an image or an agent
	}
	name := env("SUDO_USER")
	if name == "" {
		u, err := login()
		if err != nil {
			return ""
		}
		name = u.Username
	}
	if name == "root" {
		return "" // it can be anybody
	}
	return name
}
