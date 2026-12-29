package wealthfolio

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

const refreshTimeout = 90 * time.Second

// RefreshPortfolio observes an incremental refresh lifecycle on Wealthfolio's
// shared SSE bus. HTTP 202 and every broadcast lack a request correlation ID.
func (c *Client) RefreshPortfolio(ctx context.Context) (portfolio.RefreshResult, error) {
	if !c.refreshMu.TryLock() {
		return portfolio.RefreshResult{}, fmt.Errorf("another refresh is being observed by this MCP server")
	}
	defer c.refreshMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	stream, err := c.openRefreshStream(ctx)
	if err != nil {
		return portfolio.RefreshResult{}, fmt.Errorf("subscribe to Wealthfolio refresh events: %w", err)
	}
	defer func() { _ = stream.Close() }()
	if _, err := c.request(ctx, http.MethodPost, "/api/v1/portfolio/update", []byte("{}"), http.StatusAccepted); err != nil {
		return portfolio.RefreshResult{}, err
	}

	observation := observeRefresh(stream)
	if ctx.Err() == context.DeadlineExceeded {
		observation = "timedOut"
	} else if ctx.Err() != nil {
		return portfolio.RefreshResult{}, ctx.Err()
	}
	return portfolio.RefreshResult{
		Status: "accepted", CompletionStatus: "unconfirmed", Observation: observation,
	}, nil
}

func (c *Client) openRefreshStream(ctx context.Context) (io.ReadCloser, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}
	resp, err := c.subscribe(ctx)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		_ = resp.Body.Close()
		c.token.Store(nil)
		if err := c.authenticate(ctx); err != nil {
			return nil, fmt.Errorf("reauthenticate for SSE: %w", err)
		}
		resp, err = c.subscribe(ctx)
		if err != nil {
			return nil, err
		}
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || mediaType != "text/event-stream" {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("expected an SSE response, got HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (c *Client) subscribe(ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/events/stream", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	if token := c.token.Load(); token != nil {
		req.Header.Set("Authorization", "Bearer "+*token)
		req.AddCookie(&http.Cookie{Name: "wf_session", Value: *token})
	}
	// Use the refresh context as the stream deadline while preserving transport settings.
	client := *c.httpClient
	client.Timeout = 0
	return client.Do(req)
}

func observeRefresh(stream io.Reader) string {
	const (
		waiting = iota
		marketSync
		marketFinished
		portfolioUpdate
	)
	phase := waiting
	failed := false
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	var event string
	var data []string
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			key, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch key {
			case "event":
				event = value
			case "data":
				data = append(data, value)
			}
			continue
		}
		name, payload := event, strings.Join(data, "\n")
		event, data = "", nil
		if payload == "" {
			continue
		}
		switch name {
		case "market:sync-start":
			phase, failed = marketSync, false
		case "market:sync-complete":
			if phase == marketSync {
				var result struct {
					Failures []json.RawMessage `json:"failed_syncs"`
				}
				if err := json.Unmarshal([]byte(payload), &result); err != nil || result.Failures == nil {
					return "invalidEvent"
				}
				phase, failed = marketFinished, len(result.Failures) > 0
			}
		case "market:sync-error":
			if phase == marketSync {
				phase, failed = marketFinished, true
			}
		case "portfolio:update-start":
			if phase == marketFinished {
				phase = portfolioUpdate
			}
		case "portfolio:update-error":
			if phase == portfolioUpdate {
				failed = true
			}
		case "portfolio:update-complete":
			if phase == portfolioUpdate {
				if failed {
					return "failureObserved"
				}
				return "completionObserved"
			}
		}
	}
	return "streamInterrupted"
}
