package poll

import (
	"context"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
)

// maxTagPages bounds how many git tags of a repo are read: 3000.
const maxTagPages = 30

// TagPage is one page of a repo's git tags.
type TagPage struct {
	Answer
	Tags []model.GitTag
}

// Tags reads the git tags of a repo, which have no date to ask by. A page that is the same as
// last time isn't read again if the API says so. Where the latest tags come first, a page
// without news ends it, once all of them were read.
func (p *Poller) Tags(ctx context.Context, repo string, latestFirst bool, fetch func(ctx context.Context, page int, etag string) (TagPage, error)) error {
	before, complete := p.tagPages[repo]
	var etags []string
	for page := 1; page <= maxTagPages; page++ {
		etag := ""
		if page <= len(before) {
			etag = before[page-1]
		}
		pg, err := fetch(ctx, page, etag)
		if err != nil {
			return err
		}
		etags = append(etags, pg.ETag)
		if pg.Unchanged {
			if page == len(before) {
				break
			}
			continue
		}
		p.capture(repo, "tags", pg.Body)
		news, err := p.Store.SaveGitTags(ctx, pg.Tags)
		if err != nil {
			return err
		}
		if len(pg.Tags) < PerPage || latestFirst && complete && !news {
			break
		}
	}
	if p.tagPages == nil {
		p.tagPages = map[string][]string{}
	}
	p.tagPages[repo] = etags
	metrics.PollLastSuccess.WithLabelValues(p.Source, repo, "tags").SetToCurrentTime()
	return nil
}
