package normalize

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// named lists the places that the changed files name themselves, by file.
func (f Facts) named() map[string][]model.Place {
	var out map[string][]model.Place
	for _, b := range f.ImageBumps {
		p := model.Place{Service: b.Service}
		if b.Env != nil {
			p.Env = *b.Env
		}
		if p == (model.Place{}) || slices.Contains(out[b.File], p) {
			continue
		}
		if out == nil {
			out = map[string][]model.Place{}
		}
		out[b.File] = append(out[b.File], p)
	}
	return out
}

// placeImages gives every image-tag change the env and service that the rules find for
// its file alone, and keeps them with the event, which has only one of each itself: from
// the first rules that match any of the files. before is the event as it was when the
// rules started.
//
// It leaves out the versions of images that aren't the service's, or of which that
// can't be told.
func (e *Engine) placeImages(ev *model.Event, before model.Event, f Facts) error {
	if len(f.ImageBumps) == 0 {
		return nil
	}
	infer := func(b model.ImageBump, f Facts) (model.Event, error) {
		at := before
		if b.Env != nil {
			at.Env = *b.Env
		}
		at.Service = cmp.Or(b.Service, at.Service)
		err := e.Infer(&at, f)
		return at, err
	}
	whole, failed := infer(model.ImageBump{}, f)
	facts := f
	facts.PathsTruncated = false // this one file is known
	var kept []model.ImageBump
	for _, b := range f.ImageBumps {
		facts.Paths = []string{b.File}
		at, err := infer(b, facts)
		if err != nil {
			failed = err
		} else {
			b.Service = at.Service
			if b.Env == nil {
				b.Env = &at.Env
			}
		}
		service := cmp.Or(at.Service, whole.Service)
		if b.Image == "" || at.Env != "" && service != "" && ImageFits(b.Image, service, f.Repo) {
			kept = append(kept, b)
		}
	}
	return errors.Join(failed, ev.SetImageBumps(kept))
}

// ImageFits reports whether an image looks like the one of a service, which often has the
// name of its repo: shop-api for api, payments for payments-service.
func ImageFits(image, service, repo string) bool {
	base := func(s string) string { return strings.ToLower(s[strings.LastIndex(s, "/")+1:]) }
	name, svc := words(base(image)), words(strings.ToLower(service))
	return name != "" && (strings.Contains(name, svc) || strings.HasPrefix(svc, name) || name == words(base(repo)))
}

// words writes a name as "-shop-api-", so that parts are compared as a whole.
func words(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	if len(parts) == 0 {
		return ""
	}
	return "-" + strings.Join(parts, "-") + "-"
}
