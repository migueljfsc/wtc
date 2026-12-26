package poll

import (
	"errors"
	"time"

	"github.com/migueljfsc/wtc/internal/ingest/enrich"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// change is what a merged change did to files. Every sweep sees the latest ones again,
// but their files stay the same.
type change struct {
	own     *enrich.Patterns // that it was read with
	facts   normalize.Facts
	payload string
	used    time.Time
}

// Enrich adds to ef what a merged change did to files, which read fetches when they
// aren't known yet. id is another one if they are others. What went wrong is returned
// once, unless another try may help.
func (p *Poller) Enrich(ef *normalize.EventFacts, id string, read func() (enrich.Change, error)) error {
	own, now := p.Images.Load(), time.Now()
	c := p.known[id]
	if c == nil || c.own != own {
		files, err := read()
		if err != nil {
			return err
		}
		err = enrich.Apply(ef, files, own)
		if errors.As(err, new(*enrich.ReadError)) {
			return err
		}
		if p.known == nil {
			p.known = map[string]*change{}
		}
		for id, old := range p.known {
			if now.Sub(old.used) > Overlap {
				delete(p.known, id)
			}
		}
		p.known[id] = &change{own, ef.Facts, ef.Event.Payload, now}
		return err
	}
	c.used = now
	ef.Facts.Paths, ef.Facts.PathsTruncated, ef.Facts.Named = c.facts.Paths, c.facts.PathsTruncated, c.facts.Named
	ef.Event.Payload = c.payload
	return nil
}
