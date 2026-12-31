package wealthfolio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

func readJSON[T any](ctx context.Context, c *Client, method, path string, body any) (T, error) {
	var result T
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return result, fmt.Errorf("encode %s: %w", path, err)
		}
	}
	data, err := c.doAuthenticatedRequest(ctx, method, path, payload)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return result, fmt.Errorf("decode %s: %w", path, err)
	}
	return result, nil
}

func (c *Client) GetSettings(ctx context.Context) (portfolio.Settings, error) {
	return readJSON[portfolio.Settings](ctx, c, http.MethodGet, "/api/v1/settings", nil)
}

func (c *Client) GetAccountValuation(ctx context.Context, accountID, date string) (portfolio.AccountValuation, error) {
	query := url.Values{"accountId": {accountID}, "startDate": {date}, "endDate": {date}}
	rows, err := readJSON[[]portfolio.AccountValuation](ctx, c, http.MethodGet, "/api/v1/valuations/history?"+query.Encode(), nil)
	if err != nil {
		return portfolio.AccountValuation{}, err
	}
	if rows != nil && len(rows) == 0 {
		return portfolio.AccountValuation{}, fmt.Errorf("expected one account valuation on %s: %w", date, portfolio.ErrAccountValuationNotFound)
	}
	if len(rows) != 1 || rows[0].ValuationDate != date || rows[0].AccountID != accountID {
		return portfolio.AccountValuation{}, fmt.Errorf("expected one account valuation on %s", date)
	}
	return rows[0], nil
}

type performanceResponse struct {
	Scope struct {
		Currency string `json:"currency"`
	} `json:"scope"`
	Period struct {
		StartDate string `json:"startDate"`
		EndDate   string `json:"endDate"`
	} `json:"period"`
	Summary struct {
		Amount       json.Number `json:"amount"`
		Basis        string      `json:"basis"`
		AmountStatus string      `json:"amountStatus"`
		Reasons      []string    `json:"reasons"`
	} `json:"summary"`
	Risk struct {
		Volatility  json.Number `json:"volatility"`
		MaxDrawdown json.Number `json:"maxDrawdown"`
	} `json:"risk"`
	DataQuality struct {
		Status string `json:"status"`
	} `json:"dataQuality"`
	Returns struct {
		TWR                   json.RawMessage       `json:"twr"`
		MoneyWeighted         *portfolio.ReturnView `json:"moneyWeighted"`
		ReturnOnCost          *portfolio.ReturnView `json:"returnOnCost"`
		AnnualizedTWR         json.Number           `json:"annualizedTwr"`
		IRR                   json.Number           `json:"irr"`
		AnnualizedIRR         json.Number           `json:"annualizedIrr"`
		ValueReturn           json.Number           `json:"valueReturn"`
		AnnualizedValueReturn json.Number           `json:"annualizedValueReturn"`
	} `json:"returns"`
}

func (c *Client) GetPerformance(ctx context.Context, accountIDs []string, startDate, endDate string) (portfolio.Performance, error) {
	if len(accountIDs) == 0 {
		return portfolio.Performance{}, fmt.Errorf("performance requires an explicit non-empty account scope")
	}

	body := map[string]any{
		"itemType": "account", "itemId": "all", "startDate": startDate, "endDate": endDate,
		"filter": map[string]any{"type": "accounts", "accountIds": accountIDs},
	}
	raw, err := readJSON[performanceResponse](ctx, c, http.MethodPost, "/api/v1/performance/summary", body)
	if err != nil {
		return portfolio.Performance{}, err
	}
	return raw.normalize()
}

func (raw performanceResponse) normalize() (portfolio.Performance, error) {
	result := portfolio.Performance{
		Currency: raw.Scope.Currency, StartDate: raw.Period.StartDate, EndDate: raw.Period.EndDate,
		Gain: raw.Summary.Amount, GainBasis: raw.Summary.Basis, GainStatus: raw.Summary.AmountStatus,
		Quality: raw.DataQuality.Status, Warnings: raw.Summary.Reasons,
		Volatility: raw.Risk.Volatility, MaxDrawdown: raw.Risk.MaxDrawdown,
	}
	returns := raw.Returns
	twr := bytes.TrimSpace(returns.TWR)
	if len(twr) == 0 {
		return result, fmt.Errorf("performance response is missing returns.twr")
	}
	if twr[0] == '{' {
		// Wealthfolio 3.14 uses nullable values in named return views.
		if returns.MoneyWeighted == nil || returns.ReturnOnCost == nil {
			return result, fmt.Errorf("performance response is missing named return views")
		}
		if err := json.Unmarshal(twr, &result.TWR); err != nil {
			return result, fmt.Errorf("decode performance TWR: %w", err)
		}
		result.MoneyWeighted = *returns.MoneyWeighted
		result.ValueReturn = *returns.ReturnOnCost
		result.ValueReturnMethod = "returnOnCost"
	} else {
		// Wealthfolio 3.8 and 3.13 return decimal ratios directly.
		if err := json.Unmarshal(twr, &result.TWR.Period); err != nil {
			return result, fmt.Errorf("decode performance TWR: %w", err)
		}
		result.TWR.Annualized = returns.AnnualizedTWR
		result.MoneyWeighted = portfolio.ReturnView{Period: returns.IRR, Annualized: returns.AnnualizedIRR}
		result.ValueReturn = portfolio.ReturnView{Period: returns.ValueReturn, Annualized: returns.AnnualizedValueReturn}
		result.ValueReturnMethod = "valueReturn"
	}
	return result, nil
}
