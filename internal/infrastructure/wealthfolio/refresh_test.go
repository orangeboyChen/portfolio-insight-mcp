package wealthfolio

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestObserveRefresh(t *testing.T) {
	event := func(name, data string) string { return "event: " + name + "\ndata: " + data + "\n\n" }
	start := event("market:sync-start", "null")
	marketOK := event("market:sync-complete", `{"failed_syncs":[]}`)
	update := event("portfolio:update-start", "null")
	end := event("portfolio:update-complete", "null")
	for _, tc := range []struct{ name, stream, want string }{
		{"full lifecycle with old and duplicate events", end + update + start + start + marketOK + marketOK + update + update + end, "completionObserved"},
		{"unrelated portfolio job", update + end, "streamInterrupted"},
		{"disconnected mid-event", start + marketOK + update + strings.TrimSuffix(end, "\n"), "streamInterrupted"},
		{"portfolio failed before completion", start + marketOK + update + event("portfolio:update-error", `"failed"`) + end, "failureObserved"},
		{"market error followed by recalculation", start + event("market:sync-error", `"failed"`) + update + end, "failureObserved"},
		{"market partial failure", start + event("market:sync-complete", `{"failed_syncs":[["asset","failed"]]}`) + update + end, "failureObserved"},
		{"malformed market event", start + event("market:sync-complete", `{}`) + update + end, "invalidEvent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := observeRefresh(strings.NewReader(tc.stream)); got != tc.want {
				t.Fatalf("observation = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRefreshDeadlineAndConcurrentCall(t *testing.T) {
	posted, closed := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/status":
			_, _ = fmt.Fprint(w, `{"requiresPassword":false}`)
		case "/api/v1/events/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(closed)
		case "/api/v1/portfolio/update":
			w.WriteHeader(http.StatusAccepted)
			close(posted)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := client.RefreshPortfolio(ctx)
		if err == nil && (result.Observation != "timedOut" || result.CompletionStatus != "unconfirmed") {
			err = fmt.Errorf("unexpected refresh result: %+v", result)
		}
		done <- err
	}()
	select {
	case <-posted:
	case <-ctx.Done():
		t.Fatal("refresh was not accepted")
	}
	if _, err := client.RefreshPortfolio(t.Context()); err == nil || !strings.Contains(err.Error(), "another refresh") {
		t.Fatalf("concurrent refresh returned %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("SSE connection was not closed")
	}
}
