package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/migueljfsc/wtc/internal/suggest"
)

// setting is a key that a section of the config can have.
type setting struct {
	name string
	of   reflect.Type
}

// settings lists the keys of a section, none for anything else.
func settings(t reflect.Type) (list []setting) {
	if t.Kind() != reflect.Struct {
		return nil
	}
	for f := range t.Fields() {
		if name, _, _ := strings.Cut(f.Tag.Get("yaml"), ","); name != "" && name != "-" {
			list = append(list, setting{name, f.Type})
		}
	}
	return list
}

// unknownKeys names every key in a config file that wtc would ignore, with its line and
// what was probably meant.
func unknownKeys(doc *yaml.Node, t reflect.Type) (unknown []string) {
	check(doc, t, "", func(line int, path, meant string) {
		unknown = append(unknown, fmt.Sprintf("line %d: %s; %s", line, path, meant))
	})
	return unknown
}

func check(node *yaml.Node, t reflect.Type, path string, report func(line int, path, meant string)) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case node.Kind == yaml.DocumentNode:
		for _, n := range node.Content {
			check(n, t, path, report)
		}
	case node.Kind == yaml.SequenceNode && t.Kind() == reflect.Slice:
		for i, n := range node.Content {
			check(n, t.Elem(), fmt.Sprintf("%s[%d]", path, i), report)
		}
	case node.Kind == yaml.MappingNode && t.Kind() == reflect.Struct:
		known := settings(t)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			at := slices.IndexFunc(known, func(s setting) bool { return s.name == key.Value })
			switch {
			case at >= 0:
				check(value, known[at].of, join(path, key.Value), report)
			case key.Tag != "!!merge": // what is merged is checked where it is written
				report(key.Line, join(path, key.Value), meant(key.Value, path, known))
			}
		}
	}
}

func join(path, key string) string { return strings.TrimPrefix(path+"."+key, ".") }

// meant says what an unknown key in a section should probably be.
func meant(key, section string, known []setting) string {
	var names []string
	for _, s := range known {
		names = append(names, s.name)
	}
	if near := suggest.Nearest(key, names); near != "" {
		return "did you mean " + join(section, near) + "?"
	}
	if places := whereIs(key, reflect.TypeFor[Config](), ""); len(places) == 1 {
		return "did you mean " + places[0] + "?"
	}
	slices.Sort(names)
	of := section
	if of == "" {
		of = "the file"
	}
	return of + " has " + strings.Join(names, ", ")
}

// whereIs lists the sections that have a key.
func whereIs(key string, t reflect.Type, path string) (places []string) {
	for _, s := range settings(t) {
		if s.name == key {
			places = append(places, join(path, key))
		}
		places = append(places, whereIs(key, s.of, join(path, s.name))...)
	}
	return places
}
