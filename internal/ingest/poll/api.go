package poll

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/metrics"
)

// API sends the requests to one of the APIs that are polled. A handful of endpoints
// and one token each don't justify an SDK.
type API struct {
	source string // github, gitlab
	base   string
	header http.Header // of every request, the token among it
	client *http.Client
}

// NewAPI returns the API at base. header goes along with every request.
func NewAPI(source, base string, header http.Header) *API {
	return &API{source: source, base: base, header: header, client: &http.Client{Timeout: 30 * time.Second}}
}

// Answer is what the API said.
type Answer struct {
	Body      []byte // untouched, for capture mode
	ETag      string // stands for the body, "" if the API gave none
	Unchanged bool   // it is what the ETag of IfChanged stands for, and comes without the body
}

// IfChanged is the header that asks for an answer only if it isn't the one known by
// etag. GitHub doesn't count the others towards its limit.
func IfChanged(etag string) http.Header {
	if etag == "" {
		return nil
	}
	return http.Header{"If-None-Match": {etag}}
}

// Get performs one GET. header adds to the usual ones or replaces them. Anything but a
// success is a *StatusError.
func (a *API) Get(ctx context.Context, path string, params url.Values, header http.Header) (Answer, error) {
	u := a.base + path
	if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Answer{}, fmt.Errorf("build request: %w", err)
	}
	for _, h := range []http.Header{a.header, header} {
		for k, v := range h {
			req.Header[k] = v
		}
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return Answer{}, fmt.Errorf("%s api %s: %w", a.source, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return Answer{}, fmt.Errorf("%s api %s: read body: %w", a.source, path, err)
	}
	if left, err := strconv.Atoi(quota(resp.Header, "Remaining")); err == nil {
		metrics.PollQuota.WithLabelValues(a.source).Set(float64(left))
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		return Answer{Body: body, ETag: resp.Header.Get("ETag")}, nil
	case resp.StatusCode == http.StatusNotModified && req.Header.Get("If-None-Match") != "":
		return Answer{ETag: req.Header.Get("If-None-Match"), Unchanged: true}, nil
	}
	return Answer{}, statusError(a.source+" api "+path, resp, body)
}

// quota reads one of the headers about the limit: X-RateLimit-… of GitHub, RateLimit-…
// of GitLab.
func quota(h http.Header, name string) string {
	return cmp.Or(h.Get("X-RateLimit-"+name), h.Get("RateLimit-"+name))
}

// StatusError is an answer that is no success.
type StatusError struct {
	Code    int
	Limited bool          // the API was asked too often
	Wait    time.Duration // and wants to be left alone for this long; 0 = it doesn't say
	text    string
}

func (e *StatusError) Error() string { return e.text }

func statusError(what string, resp *http.Response, body []byte) error {
	reply := ErrorText(body)
	e := &StatusError{Code: resp.StatusCode, text: fmt.Sprintf("%s: HTTP %d: %s", what, resp.StatusCode, reply)}
	if e.Code != http.StatusForbidden && e.Code != http.StatusTooManyRequests {
		return e
	}
	after, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	usedUp := quota(resp.Header, "Remaining") == "0"
	e.Limited = e.Code == http.StatusTooManyRequests || err == nil || usedUp || strings.Contains(strings.ToLower(reply), "rate limit")
	switch reset, resetErr := strconv.ParseInt(quota(resp.Header, "Reset"), 10, 64); {
	case err == nil:
		e.Wait = time.Duration(after) * time.Second
	case usedUp && resetErr == nil:
		now, err := http.ParseTime(resp.Header.Get("Date")) // of the clock that reset goes by
		if err != nil {
			now = time.Now()
		}
		e.Wait = time.Unix(reset, 0).Sub(now)
	}
	return e
}

func hasCode(err error, codes ...int) bool {
	var e *StatusError
	if !errors.As(err, &e) {
		return false
	}
	for _, c := range codes {
		if e.Code == c {
			return true
		}
	}
	return false
}

// NotFound reports whether what was asked for doesn't exist, or the token can't see it.
func NotFound(err error) bool { return hasCode(err, http.StatusNotFound) }

// Stops reports whether an error is about all requests and not only the one that it
// came from: there were too many, or the token is no good.
func Stops(err error) bool {
	var e *StatusError
	return errors.As(err, &e) && e.Limited || hasCode(err, http.StatusUnauthorized)
}

// refused reports whether the same question gets the same error until somebody changes
// something.
func refused(err error) bool {
	return hasCode(err, http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons)
}
