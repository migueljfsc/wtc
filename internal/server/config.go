package server

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/migueljfsc/wtc/internal/config"
	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/normalize"
)

const (
	cfgKeyRules  = "rules"
	cfgKeyTags   = "tag_patterns"
	cfgKeyImages = "image_patterns"
)

// ConfigResponse is the effective config surface: the live-editable
// normalization parts (rules, tag and image patterns, override flags) plus the
// redacted static snapshot of everything else (config.View). Secrets
// never appear here — the view masks them as a constant "********" and the
// sentinel guard test in internal/config proves it.
type ConfigResponse struct {
	config.View
	Rules                   []normalize.Rule      `json:"rules"`
	TagPatterns             []string              `json:"tag_patterns"`
	ImagePatterns           []enrich.ImagePattern `json:"image_patterns"`
	RulesOverridden         bool                  `json:"rules_overridden"`
	TagPatternsOverridden   bool                  `json:"tag_patterns_overridden"`
	ImagePatternsOverridden bool                  `json:"image_patterns_overridden"`
	// Relabelling is true while stored events still have the labels of other rules.
	Relabelling bool `json:"relabelling"`
}

// loadConfigOverrides applies any DB-stored rules and patterns over the YAML
// baseline at startup, swapping the holders before ingest begins. Best-effort:
// a bad or absent override leaves the (already-installed) baseline in place.
func (s *Server) loadConfigOverrides() {
	loadOverride(s, cfgKeyRules, s.useRules)
	loadOverride(s, cfgKeyTags, s.useTagPatterns)
	loadOverride(s, cfgKeyImages, s.useImagePatterns)
}

func loadOverride[T any](s *Server, key string, use func(v []T, overridden bool) error) {
	raw, ok, err := s.store.GetConfigOverride(context.Background(), key)
	if err != nil {
		s.log.Error("load config override", "key", key, "error", err)
		return
	}
	if !ok {
		return
	}
	var v []T
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		s.log.Error("parse config override", "key", key, "error", err)
		return
	}
	if err := use(v, true); err != nil {
		s.log.Error("apply config override", "key", key, "error", err)
		return
	}
	s.log.Info("config override loaded from the database", "key", key, "count", len(v))
}

// useRules compiles rules and puts them to work. cfgMu must be held once the
// server is running.
func (s *Server) useRules(rules []normalize.Rule, overridden bool) error {
	eng, err := normalize.NewEngine(rules, normalize.WithOwnerResolver(s.ownerResolver))
	if err != nil {
		return err
	}
	s.engine.Swap(eng)
	s.curRules, s.rulesFromDB = rules, overridden
	return nil
}

// useTagPatterns is useRules for tag_patterns.
func (s *Server) useTagPatterns(patterns []string, overridden bool) error {
	res, err := normalize.NewTagResolver(patterns)
	if err != nil {
		return err
	}
	s.tags.Swap(res)
	s.curTags, s.tagsFromDB = patterns, overridden
	return nil
}

// useImagePatterns is useRules for image_patterns.
func (s *Server) useImagePatterns(patterns []enrich.ImagePattern, overridden bool) error {
	p, err := enrich.NewPatterns(patterns)
	if err != nil {
		return err
	}
	s.images.Swap(p)
	s.curImages, s.imagesFromDB = patterns, overridden
	return nil
}

func (s *Server) snapshotConfig() ConfigResponse {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	rules := s.curRules
	if rules == nil {
		rules = []normalize.Rule{}
	}
	tags := s.curTags
	if tags == nil {
		tags = []string{}
	}
	images := s.curImages
	if images == nil {
		images = []enrich.ImagePattern{}
	}
	return ConfigResponse{
		View:                    s.configView,
		Rules:                   rules,
		TagPatterns:             tags,
		ImagePatterns:           images,
		RulesOverridden:         s.rulesFromDB,
		TagPatternsOverridden:   s.tagsFromDB,
		ImagePatternsOverridden: s.imagesFromDB,
		Relabelling:             s.relabelling.Load() > 0,
	}
}

func (s *Server) handleConfig(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, s.snapshotConfig())
}

// handlePutRules validates, persists and hot-reloads a new rule set, for stored events
// as well. A rule that fails to compile (bad glob/template) is rejected with 400 and
// nothing changes.
func (s *Server) handlePutRules(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rules []normalize.Rule `json:"rules"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	if _, err := normalize.NewEngine(body.Rules); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid rules: "+err.Error())
		return
	}
	overrideConfig(s, w, r, cfgKeyRules, body.Rules, s.useRules)
}

// handleResetRules drops the override and reloads the YAML baseline.
func (s *Server) handleResetRules(w http.ResponseWriter, r *http.Request) {
	resetConfig(s, w, r, cfgKeyRules, s.fileRules, s.useRules)
}

func (s *Server) handlePutTagPatterns(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TagPatterns []string `json:"tag_patterns"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	if _, err := normalize.NewTagResolver(body.TagPatterns); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid tag_patterns: "+err.Error())
		return
	}
	overrideConfig(s, w, r, cfgKeyTags, body.TagPatterns, s.useTagPatterns)
}

func (s *Server) handleResetTagPatterns(w http.ResponseWriter, r *http.Request) {
	resetConfig(s, w, r, cfgKeyTags, s.fileTags, s.useTagPatterns)
}

func (s *Server) handlePutImagePatterns(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ImagePatterns []enrich.ImagePattern `json:"image_patterns"`
	}
	if !s.decodeBody(w, r, &body) {
		return
	}
	if _, err := enrich.NewPatterns(body.ImagePatterns); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid "+err.Error())
		return
	}
	overrideConfig(s, w, r, cfgKeyImages, body.ImagePatterns, s.useImagePatterns)
}

func (s *Server) handleResetImagePatterns(w http.ResponseWriter, r *http.Request) {
	resetConfig(s, w, r, cfgKeyImages, s.fileImages, s.useImagePatterns)
}

// overrideConfig stores v, which the caller has validated, and puts it to work.
func overrideConfig[T any](s *Server, w http.ResponseWriter, r *http.Request, key string, v []T, use func([]T, bool) error) {
	raw, err := json.Marshal(v)
	if err != nil {
		s.configFailed(w, key, err)
		return
	}
	s.changeConfig(w, key,
		func() error { return s.store.SetConfigOverride(r.Context(), key, string(raw)) },
		func() error { return use(v, true) })
}

// resetConfig drops the stored override and goes back to the YAML baseline.
func resetConfig[T any](s *Server, w http.ResponseWriter, r *http.Request, key string, baseline []T, use func([]T, bool) error) {
	s.changeConfig(w, key,
		func() error { return s.store.DeleteConfigOverride(r.Context(), key) },
		func() error { return use(baseline, false) })
}

// changeConfig persists a change and applies it as one step: of two edits at the
// same time, the one that is stored last is also the one that runs.
func (s *Server) changeConfig(w http.ResponseWriter, key string, persist, apply func() error) {
	s.cfgMu.Lock()
	err := persist()
	if err == nil {
		err = apply()
	}
	s.cfgMu.Unlock()
	if err != nil {
		s.configFailed(w, key, err)
		return
	}
	if key == cfgKeyRules {
		s.relabelStored()
	}
	s.writeJSON(w, http.StatusOK, s.snapshotConfig())
}

func (s *Server) configFailed(w http.ResponseWriter, key string, err error) {
	s.log.Error("change config", "key", key, "error", err)
	s.writeError(w, http.StatusInternalServerError, "storage error")
}

// decodeBody reads a bounded JSON request body into v, writing a 400 on
// failure. Returns false when the caller should stop.
func (s *Server) decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(body).Decode(v); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}
