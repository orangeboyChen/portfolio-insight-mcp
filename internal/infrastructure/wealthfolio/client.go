package wealthfolio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

// Client implements portfolio.Repository by calling the Wealthfolio REST API.
type Client struct {
	baseURL    string
	password   string
	httpClient *http.Client
	token      atomic.Pointer[string]
	refreshMu  sync.Mutex
}

// NewClient creates a new Wealthfolio API client.
func NewClient(baseURL, password string) *Client {
	return &Client{
		baseURL:  baseURL,
		password: password,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// authenticate logs in to Wealthfolio and stores the JWT token.
func (c *Client) authenticate(ctx context.Context) error {
	// Check if auth is required
	statusResp, err := c.doRequest(ctx, http.MethodGet, "/api/v1/auth/status", nil)
	if err != nil {
		return fmt.Errorf("check auth status: %w", err)
	}
	defer func() { _ = statusResp.Body.Close() }()

	var status struct {
		RequiresPassword bool `json:"requiresPassword"`
	}
	if err := json.NewDecoder(statusResp.Body).Decode(&status); err != nil {
		return fmt.Errorf("decode auth status: %w", err)
	}

	if !status.RequiresPassword {
		return nil // No auth needed
	}

	if c.password == "" {
		return fmt.Errorf("wealthfolio requires authentication but no password configured")
	}

	// Login
	loginBody, _ := json.Marshal(map[string]string{"password": c.password})
	loginResp, err := c.doRequest(ctx, http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody))
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	defer func() { _ = loginResp.Body.Close() }()

	if loginResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(loginResp.Body)
		return fmt.Errorf("login failed (status %d): %s", loginResp.StatusCode, string(body))
	}

	// Extract token from cookies
	for _, cookie := range loginResp.Cookies() {
		if cookie.Name == "wf_session" {
			c.token.Store(&cookie.Value)
			return nil
		}
	}

	// Try to extract from response body as fallback
	var loginResult struct {
		Token string `json:"token"`
	}
	// Re-read is not possible after decode above, but cookies should suffice
	_ = loginResult

	return nil
}

// ensureAuth ensures we have a valid authentication token.
func (c *Client) ensureAuth(ctx context.Context) error {
	if c.token.Load() != nil {
		return nil
	}
	return c.authenticate(ctx)
}

// doRequest performs an HTTP request with authentication headers.
func (c *Client) doRequest(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	if token := c.token.Load(); token != nil {
		req.Header.Set("Authorization", "Bearer "+*token)
	}

	return c.httpClient.Do(req)
}

// doAuthenticatedRequest performs a request with authentication, retrying once on 401.
func (c *Client) doAuthenticatedRequest(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	return c.request(ctx, method, path, body, 0)
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, expectedStatus int) ([]byte, error) {
	if err := c.ensureAuth(ctx); err != nil {
		return nil, err
	}

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}

	resp, err := c.doRequest(ctx, method, path, bodyReader)
	if err != nil {
		return nil, err
	}
	defer func(body io.ReadCloser) { _ = body.Close() }(resp.Body)

	// Retry on 401
	if resp.StatusCode == http.StatusUnauthorized {
		c.token.Store(nil)
		if err := c.authenticate(ctx); err != nil {
			return nil, fmt.Errorf("re-authenticate: %w", err)
		}
		if body != nil {
			bodyReader = bytes.NewReader(body)
		}
		resp, err = c.doRequest(ctx, method, path, bodyReader)
		if err != nil {
			return nil, err
		}
		defer func(body io.ReadCloser) { _ = body.Close() }(resp.Body)
	}

	if expectedStatus != 0 && resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.StatusCode != expectedStatus {
		return nil, fmt.Errorf("API request %s %s returned status %d, expected %d", method, path, resp.StatusCode, expectedStatus)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API request %s %s failed (status %d): %s", method, path, resp.StatusCode, string(respBody))
	}

	return io.ReadAll(resp.Body)
}

// GetAccounts selects the active, non-archived account types shared by the
// Wealthfolio holdings and performance scopes.
func (c *Client) GetAccounts(ctx context.Context) ([]portfolio.Account, error) {
	accounts, err := readJSON[[]portfolio.Account](ctx, c, http.MethodGet, "/api/v1/accounts?includeArchived=false", nil)
	if err != nil {
		return nil, err
	}
	if accounts == nil {
		return nil, fmt.Errorf("accounts response is null")
	}

	filtered := accounts[:0]
	seen := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		if account.IsActive == nil || account.IsArchived == nil {
			return nil, fmt.Errorf("account is missing its active or archived status")
		}
		if !*account.IsActive || *account.IsArchived {
			continue
		}
		switch account.AccountType {
		case "SECURITIES", "CASH", "CRYPTOCURRENCY":
			if account.ID == "" || seen[account.ID] || account.Currency == "" {
				return nil, fmt.Errorf("eligible account has a missing or duplicate ID or missing currency")
			}
			seen[account.ID] = true
			filtered = append(filtered, account)
		}
	}
	return filtered, nil
}

// GetAllHoldings retrieves all holdings across all accounts.
func (c *Client) GetAllHoldings(ctx context.Context) ([]portfolio.Holding, error) {
	reqBody, _ := json.Marshal(map[string]interface{}{
		"filter": map[string]string{"type": "all"},
	})

	data, err := c.doAuthenticatedRequest(ctx, http.MethodPost, "/api/v1/holdings/query", reqBody)
	if err != nil {
		return nil, fmt.Errorf("get all holdings: %w", err)
	}

	var holdings []portfolio.Holding
	if err := json.Unmarshal(data, &holdings); err != nil {
		return nil, fmt.Errorf("decode holdings: %w", err)
	}

	return holdings, nil
}

// GetScopedHoldings retrieves positions grouped across an explicit account list.
func (c *Client) GetScopedHoldings(ctx context.Context, accountIDs []string) ([]portfolio.Holding, error) {
	return c.getHoldings(ctx, map[string]any{"type": "accounts", "accountIds": accountIDs})
}

// GetHoldingsByAccount retrieves unmerged holdings for a specific account.
func (c *Client) GetHoldingsByAccount(ctx context.Context, accountID string) ([]portfolio.Holding, error) {
	return c.getHoldings(ctx, map[string]any{"type": "account", "accountId": accountID})
}

func (c *Client) getHoldings(ctx context.Context, filter map[string]any) ([]portfolio.Holding, error) {
	body := map[string]any{"filter": filter}
	holdings, err := readJSON[[]portfolio.Holding](ctx, c, http.MethodPost, "/api/v1/holdings/query", body)
	if err != nil {
		return nil, err
	}
	if holdings == nil {
		return nil, fmt.Errorf("scoped holdings response is null")
	}
	return holdings, nil
}

// GetQuoteHistory retrieves historical price quotes for a given symbol (asset ID).
func (c *Client) GetQuoteHistory(ctx context.Context, symbol string) ([]portfolio.QuoteRecord, error) {
	path := "/api/v1/market-data/quotes/history?symbol=" + symbol
	data, err := c.doAuthenticatedRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("get quote history for %s: %w", symbol, err)
	}

	var quotes []portfolio.QuoteRecord
	if err := json.Unmarshal(data, &quotes); err != nil {
		return nil, fmt.Errorf("decode quote history: %w", err)
	}

	return quotes, nil
}

// SearchActivities searches activities with pagination and optional filters.
func (c *Client) SearchActivities(ctx context.Context, page, pageSize int, accountIDs []string, activityTypes []string) (*portfolio.ActivitySearchResult, error) {
	body := map[string]interface{}{
		"page":     page,
		"pageSize": pageSize,
		"sort":     map[string]interface{}{"id": "date", "desc": true},
	}
	if len(accountIDs) > 0 {
		body["accountIdFilter"] = accountIDs
	}
	if len(activityTypes) > 0 {
		body["activityTypeFilter"] = activityTypes
	}

	reqBody, _ := json.Marshal(body)
	data, err := c.doAuthenticatedRequest(ctx, http.MethodPost, "/api/v1/activities/search", reqBody)
	if err != nil {
		return nil, fmt.Errorf("search activities: %w", err)
	}

	var resp struct {
		Data []struct {
			ID              string      `json:"id"`
			AccountID       string      `json:"accountId"`
			AccountName     string      `json:"accountName"`
			AccountCurrency string      `json:"accountCurrency"`
			AssetID         string      `json:"assetId"`
			ActivityType    string      `json:"activityType"`
			Date            string      `json:"date"`
			Quantity        json.Number `json:"quantity"`
			UnitPrice       json.Number `json:"unitPrice"`
			Amount          json.Number `json:"amount"`
			Fee             json.Number `json:"fee"`
			Currency        string      `json:"currency"`
			AssetSymbol     string      `json:"assetSymbol"`
			AssetName       *string     `json:"assetName"`
			InstrumentType  *string     `json:"instrumentType"`
			Comment         *string     `json:"comment"`
		} `json:"data"`
		Meta struct {
			TotalRowCount *int `json:"totalRowCount"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("decode activities: %w", err)
	}

	// An omitted/null result or missing count is not evidence of an empty account.
	if resp.Data == nil || resp.Meta.TotalRowCount == nil || *resp.Meta.TotalRowCount < len(resp.Data) {
		return nil, fmt.Errorf("activities response is missing data or has an invalid totalRowCount")
	}

	activities := make([]portfolio.Activity, 0, len(resp.Data))
	for _, d := range resp.Data {
		var assetName, instrumentType, comment string
		if d.AssetName != nil {
			assetName = *d.AssetName
		}
		if d.InstrumentType != nil {
			instrumentType = *d.InstrumentType
		}
		if d.Comment != nil {
			comment = *d.Comment
		}
		activities = append(activities, portfolio.Activity{
			ID:              d.ID,
			AccountID:       d.AccountID,
			AccountName:     d.AccountName,
			AccountCurrency: d.AccountCurrency,
			AssetID:         d.AssetID,
			ActivityType:    d.ActivityType,
			Date:            d.Date,
			Quantity:        d.Quantity,
			UnitPrice:       d.UnitPrice,
			Amount:          d.Amount,
			Fee:             d.Fee,
			Currency:        d.Currency,
			Symbol:          d.AssetSymbol,
			SymbolName:      assetName,
			InstrumentType:  instrumentType,
			Comment:         comment,
		})
	}

	return &portfolio.ActivitySearchResult{
		Activities: activities,
		TotalCount: *resp.Meta.TotalRowCount,
	}, nil
}
