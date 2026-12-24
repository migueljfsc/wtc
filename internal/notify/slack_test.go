package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSlackPostsText(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("content-type = %q", r.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	if err := Slack(context.Background(), srv.URL, "*hello* world"); err != nil {
		t.Fatal(err)
	}
	if got["text"] != "*hello* world" {
		t.Errorf("posted text = %q", got["text"])
	}
}

func TestSlackReportsRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid_payload", http.StatusBadRequest)
	}))
	defer srv.Close()

	err := Slack(context.Background(), srv.URL, "x")
	if err == nil {
		t.Fatal("want error on non-200 from slack")
	}
}

// Sink URLs are secrets and send errors are logged.
func TestSendErrorsHideTheURL(t *testing.T) {
	for _, dead := range []string{
		"http://127.0.0.1:1/services/T000/B000/hunter2", // refuses connections
		"http://127.0.0.1:1/%zz/hunter2",                // doesn't parse
	} {
		err := Slack(context.Background(), dead, "x")
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("slack error = %v, want one without the URL", err)
		}
		d := &Dispatcher{client: http.DefaultClient}
		err = d.sendWebhook(context.Background(), delivery{sub: &compiledSub{sink: Sink{URL: dead}}})
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("webhook error = %v, want one without the URL", err)
		}
	}
}
