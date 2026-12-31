package model

// GitTag is a name that a repo gave to a commit, such as v1.4.2.
type GitTag struct {
	Source Source
	Repo   string
	Name   string
	Commit string
}
