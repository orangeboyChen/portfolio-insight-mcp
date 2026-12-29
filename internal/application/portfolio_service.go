package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

// PortfolioService provides application-level use cases for portfolio data retrieval.
type PortfolioService struct {
	repo portfolio.Repository
	now  func() time.Time
}

// NewPortfolioService creates a new PortfolioService.
func NewPortfolioService(repo portfolio.Repository) *PortfolioService {
	return &PortfolioService{repo: repo, now: time.Now}
}

// RefreshPortfolio requests a Wealthfolio update and observes the shared event stream.
func (s *PortfolioService) RefreshPortfolio(ctx context.Context) (portfolio.RefreshResult, error) {
	return s.repo.RefreshPortfolio(ctx)
}

// activeHoldings loads single-account positions to keep mixed source rows out of totals.
func (s *PortfolioService) activeHoldings(ctx context.Context, accounts []portfolio.Account) ([]portfolio.Holding, error) {
	holdings := make([]portfolio.Holding, 0)
	for _, account := range accounts {
		positions, err := s.repo.GetHoldingsByAccount(ctx, account.ID)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool, len(positions))
		for _, position := range positions {
			if position.AccountID != account.ID || len(position.SourceAccountIDs) != 0 {
				return nil, fmt.Errorf("single-account holdings returned an out-of-scope position")
			}
			if position.ID == "" || seen[position.ID] {
				return nil, fmt.Errorf("single-account holdings returned a missing or duplicate position ID")
			}
			seen[position.ID] = true
		}
		holdings = append(holdings, positions...)
	}
	return holdings, nil
}

// groupedHoldings keeps the upstream allocation weights and grouped position shape.
func (s *PortfolioService) groupedHoldings(ctx context.Context, accounts []portfolio.Account) ([]portfolio.Holding, error) {
	if len(accounts) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(accounts))
	allowed := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		ids = append(ids, account.ID)
		allowed[account.ID] = true
	}
	holdings, err := s.repo.GetScopedHoldings(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, h := range holdings {
		if len(h.SourceAccountIDs) == 0 && !allowed[h.AccountID] {
			return nil, fmt.Errorf("scoped holding has an out-of-scope account")
		}
		for _, accountID := range h.SourceAccountIDs {
			if !allowed[accountID] {
				return nil, fmt.Errorf("scoped holding has an out-of-scope source account")
			}
		}
	}
	return holdings, nil
}

func makeDualMoney(localAmount, baseAmount float64, localCurrency, baseCurrency string) portfolio.DualMoney {
	return portfolio.DualMoney{
		Local: portfolio.Money{Amount: json.Number(fmt.Sprintf("%.2f", localAmount)), Currency: localCurrency},
		Base:  portfolio.Money{Amount: json.Number(fmt.Sprintf("%.2f", baseAmount)), Currency: baseCurrency},
	}
}

// GetRecentActivities returns recent transaction activities (trades, dividends, etc.).
// limit controls how many records to return (default 20, max 100).
func (s *PortfolioService) GetRecentActivities(ctx context.Context, limit int) (*portfolio.ActivitySearchResult, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	result, err := s.repo.SearchActivities(ctx, 0, limit, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("search activities: %w", err)
	}

	return result, nil
}

// AssetAllocationItem represents one asset class in the allocation breakdown.
type AssetAllocationItem struct {
	AssetClass  string              `json:"assetClass"`
	MarketValue portfolio.DualMoney `json:"marketValue"`
	CostBasis   portfolio.DualMoney `json:"costBasis"`
	GainLoss    portfolio.DualMoney `json:"gainLoss"`
	GainLossPct string              `json:"gainLossPct"`
	Weight      string              `json:"weight"`
	Count       int                 `json:"holdingsCount"`
}

// AssetAllocationResult holds the full asset allocation breakdown.
type AssetAllocationResult struct {
	TotalMarketValue portfolio.DualMoney   `json:"totalMarketValue"`
	BaseCurrency     string                `json:"baseCurrency"`
	Allocation       []AssetAllocationItem `json:"allocation"`
}

// GetAssetAllocation returns portfolio allocation grouped by asset class.
func (s *PortfolioService) GetAssetAllocation(ctx context.Context) (*AssetAllocationResult, error) {
	accounts, err := s.repo.GetAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}

	holdings, err := s.groupedHoldings(ctx, accounts)
	if err != nil {
		return nil, fmt.Errorf("get all holdings: %w", err)
	}

	type classData struct {
		mvBase    float64
		cbBase    float64
		mvLocal   float64
		cbLocal   float64
		count     int
		localCcys map[string]struct{}
	}

	classes := make(map[string]*classData)
	var totalMVBase, totalMVLocal float64
	var baseCurrency string
	allLocalCcys := make(map[string]struct{})

	for _, h := range holdings {
		if baseCurrency == "" {
			baseCurrency = h.BaseCurrency
		}
		if h.LocalCurrency != "" {
			allLocalCcys[h.LocalCurrency] = struct{}{}
		}
		mvBase, _ := strconv.ParseFloat(h.MarketValue.Base.String(), 64)
		cbBase, _ := strconv.ParseFloat(h.CostBasis.Base.String(), 64)
		mvLocal, _ := strconv.ParseFloat(h.MarketValue.Local.String(), 64)
		cbLocal, _ := strconv.ParseFloat(h.CostBasis.Local.String(), 64)
		totalMVBase += mvBase
		totalMVLocal += mvLocal

		ac := h.Instrument.AssetClass
		if ac == "" {
			ac = "Other"
		}
		if classes[ac] == nil {
			classes[ac] = &classData{localCcys: make(map[string]struct{})}
		}
		classes[ac].mvBase += mvBase
		classes[ac].cbBase += cbBase
		classes[ac].mvLocal += mvLocal
		classes[ac].cbLocal += cbLocal
		classes[ac].count++
		if h.LocalCurrency != "" {
			classes[ac].localCcys[h.LocalCurrency] = struct{}{}
		}
	}

	if baseCurrency == "" {
		baseCurrency = "USD"
	}

	allocation := make([]AssetAllocationItem, 0, len(classes))
	for ac, d := range classes {
		glBase := d.mvBase - d.cbBase

		// Per-class local sum is only meaningful if all holdings in the class
		// share the same local currency; otherwise fall back to base values.
		classMVLocal, classCBLocal := d.mvBase, d.cbBase
		classLocalCcy := baseCurrency
		if len(d.localCcys) == 1 {
			for c := range d.localCcys {
				classLocalCcy = c
			}
			classMVLocal = d.mvLocal
			classCBLocal = d.cbLocal
		}
		glLocal := classMVLocal - classCBLocal

		var gainLossPct float64
		if d.cbBase > 0 {
			gainLossPct = (glBase / d.cbBase) * 100
		}
		var weight float64
		if totalMVBase > 0 {
			weight = (d.mvBase / totalMVBase) * 100
		}
		allocation = append(allocation, AssetAllocationItem{
			AssetClass:  ac,
			MarketValue: makeDualMoney(classMVLocal, d.mvBase, classLocalCcy, baseCurrency),
			CostBasis:   makeDualMoney(classCBLocal, d.cbBase, classLocalCcy, baseCurrency),
			GainLoss:    makeDualMoney(glLocal, glBase, classLocalCcy, baseCurrency),
			GainLossPct: fmt.Sprintf("%.4f", gainLossPct),
			Weight:      fmt.Sprintf("%.2f", weight),
			Count:       d.count,
		})
	}

	// Total local sum: meaningful only when all holdings share one local currency.
	totalLocalCcy := baseCurrency
	totalMVLocalFinal := totalMVBase
	if len(allLocalCcys) == 1 {
		for c := range allLocalCcys {
			totalLocalCcy = c
		}
		totalMVLocalFinal = totalMVLocal
	}

	return &AssetAllocationResult{
		TotalMarketValue: makeDualMoney(totalMVLocalFinal, totalMVBase, totalLocalCcy, baseCurrency),
		BaseCurrency:     baseCurrency,
		Allocation:       allocation,
	}, nil
}

// symbolPriceChange holds the week/month price change for a symbol derived from quote history.
type symbolPriceChange struct {
	weekChangePct  string
	monthChangePct string
}

// GetHoldingsDetail returns detailed holding information for all positions,
// including 7-day and 30-day price change percentage per symbol.
// Price changes are computed from historical quotes: (currentPrice - pastPrice) / pastPrice * 100.
func (s *PortfolioService) GetHoldingsDetail(ctx context.Context) ([]portfolio.HoldingDetail, error) {
	accounts, err := s.repo.GetAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}

	accountMap := make(map[string]string)
	for _, a := range accounts {
		accountMap[a.ID] = a.Name
	}

	holdings, err := s.groupedHoldings(ctx, accounts)
	if err != nil {
		return nil, fmt.Errorf("get all holdings: %w", err)
	}

	type holdingInfo struct {
		assetID string // instrument.id (UUID) for quote API
		price   float64
	}
	uniqueAssets := make(map[string]*holdingInfo) // keyed by instrument.id
	holdingAssets := make([]string, len(holdings))
	for i, h := range holdings {
		aid := h.Instrument.ID
		if aid == "" {
			aid = h.ID // fallback
		}
		holdingAssets[i] = aid
		if _, exists := uniqueAssets[aid]; !exists {
			price, _ := strconv.ParseFloat(h.Price.String(), 64)
			uniqueAssets[aid] = &holdingInfo{assetID: aid, price: price}
		}
	}

	now := time.Now()
	weekCutoff := now.AddDate(0, 0, -7)
	monthCutoff := now.AddDate(0, 0, -30)

	changeMap := make(map[string]*symbolPriceChange)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for assetID, info := range uniqueAssets {
		wg.Add(1)
		go func(id string, currentPrice float64) {
			defer wg.Done()

			quotes, err := s.repo.GetQuoteHistory(ctx, id)
			if err != nil || len(quotes) == 0 {
				return
			}

			sc := &symbolPriceChange{}

			var weekClose, monthClose float64
			for i := len(quotes) - 1; i >= 0; i-- {
				q := quotes[i]
				t, err := time.Parse(time.RFC3339, q.Timestamp)
				if err != nil {
					t, err = time.Parse("2006-01-02T15:04:05Z", q.Timestamp)
					if err != nil {
						continue
					}
				}
				close, _ := strconv.ParseFloat(q.Close.String(), 64)
				if close == 0 {
					continue
				}
				if weekClose == 0 && !t.After(weekCutoff) {
					weekClose = close
				}
				if monthClose == 0 && !t.After(monthCutoff) {
					monthClose = close
				}
				if weekClose != 0 && monthClose != 0 {
					break
				}
			}

			if weekClose > 0 && currentPrice > 0 {
				pct := (currentPrice - weekClose) / weekClose * 100
				sc.weekChangePct = fmt.Sprintf("%.4f", pct)
			}
			if monthClose > 0 && currentPrice > 0 {
				pct := (currentPrice - monthClose) / monthClose * 100
				sc.monthChangePct = fmt.Sprintf("%.4f", pct)
			}

			mu.Lock()
			changeMap[id] = sc
			mu.Unlock()
		}(assetID, info.price)
	}
	wg.Wait()

	details := make([]portfolio.HoldingDetail, 0, len(holdings))
	for i, h := range holdings {
		accountName := accountMap[h.AccountID]
		if accountName == "" && len(h.SourceAccountIDs) > 0 {
			names := make([]string, 0, len(h.SourceAccountIDs))
			for _, id := range h.SourceAccountIDs {
				names = append(names, accountMap[id])
			}
			accountName = strings.Join(names, ", ")
		}

		d := portfolio.HoldingDetail{
			AccountName:   accountName,
			Symbol:        h.Instrument.Symbol,
			Name:          h.Instrument.Name,
			AssetClass:    h.Instrument.AssetClass,
			LocalCurrency: h.LocalCurrency,
			BaseCurrency:  h.BaseCurrency,
			Quantity:      h.Quantity.String(),
			Price:         h.Price.String(),
			MarketValue: portfolio.DualMoney{
				Local: portfolio.Money{Amount: h.MarketValue.Local, Currency: h.LocalCurrency},
				Base:  portfolio.Money{Amount: h.MarketValue.Base, Currency: h.BaseCurrency},
			},
			CostBasis: portfolio.DualMoney{
				Local: portfolio.Money{Amount: h.CostBasis.Local, Currency: h.LocalCurrency},
				Base:  portfolio.Money{Amount: h.CostBasis.Base, Currency: h.BaseCurrency},
			},
			DayChange: portfolio.DualMoney{
				Local: portfolio.Money{Amount: h.DayChange.Local, Currency: h.LocalCurrency},
				Base:  portfolio.Money{Amount: h.DayChange.Base, Currency: h.BaseCurrency},
			},
			DayChangePct: h.DayChangePct.String(),
			TotalGain: portfolio.DualMoney{
				Local: portfolio.Money{Amount: h.TotalGain.Local, Currency: h.LocalCurrency},
				Base:  portfolio.Money{Amount: h.TotalGain.Base, Currency: h.BaseCurrency},
			},
			TotalGainPct: h.TotalGainPct.String(),
			Weight:       h.Weight.String(),
			AsOfDate:     h.AsOfDate,
		}
		aid := holdingAssets[i]
		if sc, ok := changeMap[aid]; ok {
			d.WeekChangePct = sc.weekChangePct
			d.MonthChangePct = sc.monthChangePct
		}
		details = append(details, d)
	}

	return details, nil
}

// GetQuoteHistory returns historical price data for the given symbols within a date range.
// If days > 0, it takes precedence and calculates startDate as (now - days).
// If days == 0, startDate/endDate are used directly. Defaults to 30 days if all empty.
// Each result includes the currency in which the quotes are denominated (derived from holdings data).
func (s *PortfolioService) GetQuoteHistory(ctx context.Context, symbols []string, days int, startDate, endDate string) ([]portfolio.QuoteHistoryResult, error) {
	now := time.Now()

	if days > 0 {
		startDate = now.AddDate(0, 0, -days).Format("2006-01-02")
		endDate = now.Format("2006-01-02")
	} else {
		if endDate == "" {
			endDate = now.Format("2006-01-02")
		}
		if startDate == "" {
			startDate = now.AddDate(0, 0, -30).Format("2006-01-02")
		}
	}

	// Build mappings from holdings:
	// - symbol -> asset_id (instrument.id): for resolving LLM-provided symbols to Wealthfolio internal IDs
	// - asset_id -> currency: for annotating quote results with currency
	// - asset_id -> symbol: for showing human-readable symbol in results
	holdings, _ := s.repo.GetAllHoldings(ctx)
	symbolToAssetID := make(map[string]string)   // e.g. "AAPL" -> "uuid..."
	assetIDToCurrency := make(map[string]string) // e.g. "uuid..." -> "USD"
	assetIDToSymbol := make(map[string]string)   // e.g. "uuid..." -> "AAPL"
	for _, h := range holdings {
		if h.Instrument.ID != "" {
			if h.Instrument.Symbol != "" {
				symbolToAssetID[h.Instrument.Symbol] = h.Instrument.ID
				assetIDToSymbol[h.Instrument.ID] = h.Instrument.Symbol
			}
			if h.Instrument.Currency != "" {
				assetIDToCurrency[h.Instrument.ID] = h.Instrument.Currency
			}
		}
	}

	// Resolve symbols to asset IDs for the quote API.
	// If no symbols specified, use all unique asset IDs from holdings.
	type queryItem struct {
		assetID  string
		symbol   string
		currency string
	}
	var queries []queryItem

	if len(symbols) == 0 {
		seen := make(map[string]bool)
		for _, h := range holdings {
			aid := h.Instrument.ID
			if aid != "" && !seen[aid] {
				seen[aid] = true
				queries = append(queries, queryItem{
					assetID:  aid,
					symbol:   h.Instrument.Symbol,
					currency: assetIDToCurrency[aid],
				})
			}
		}
	} else {
		for _, sym := range symbols {
			aid, ok := symbolToAssetID[sym]
			if !ok {
				// If not found in mapping, try using it directly as asset_id
				aid = sym
			}
			displaySymbol := sym
			if s, ok := assetIDToSymbol[aid]; ok {
				displaySymbol = s
			}
			queries = append(queries, queryItem{
				assetID:  aid,
				symbol:   displaySymbol,
				currency: assetIDToCurrency[aid],
			})
		}
	}

	results := make([]portfolio.QuoteHistoryResult, 0, len(queries))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, q := range queries {
		wg.Add(1)
		go func(item queryItem) {
			defer wg.Done()

			quotes, err := s.repo.GetQuoteHistory(ctx, item.assetID)
			if err != nil || len(quotes) == 0 {
				mu.Lock()
				results = append(results, portfolio.QuoteHistoryResult{
					Symbol:    item.symbol,
					Currency:  item.currency,
					Quotes:    nil,
					StartDate: startDate,
					EndDate:   endDate,
				})
				mu.Unlock()
				return
			}

			// Filter quotes within [startDate, endDate]
			filtered := make([]portfolio.QuoteRecord, 0)
			for _, qr := range quotes {
				t, err := time.Parse(time.RFC3339, qr.Timestamp)
				if err != nil {
					t, err = time.Parse("2006-01-02T15:04:05Z", qr.Timestamp)
					if err != nil {
						continue
					}
				}
				dateStr := t.Format("2006-01-02")
				if dateStr >= startDate && dateStr <= endDate {
					filtered = append(filtered, qr)
				}
			}

			mu.Lock()
			results = append(results, portfolio.QuoteHistoryResult{
				Symbol:    item.symbol,
				Currency:  item.currency,
				Quotes:    filtered,
				StartDate: startDate,
				EndDate:   endDate,
			})
			mu.Unlock()
		}(q)
	}
	wg.Wait()

	return results, nil
}

// AccountInfo is a safe-to-expose account record for MCP consumers.
type AccountInfo struct {
	Name         string `json:"name"`
	AccountType  string `json:"accountType"`
	Currency     string `json:"currency"`
	TrackingMode string `json:"trackingMode"`
	Group        string `json:"group,omitempty"`
}

// AccountListResult wraps the account list for MCP output.
type AccountListResult struct {
	Accounts []AccountInfo `json:"accounts"`
}

// GetAccounts returns the list of active accounts with metadata.
func (s *PortfolioService) GetAccounts(ctx context.Context) (*AccountListResult, error) {
	accounts, err := s.repo.GetAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("get accounts: %w", err)
	}

	infos := make([]AccountInfo, 0, len(accounts))
	for _, a := range accounts {
		infos = append(infos, AccountInfo{
			Name:         a.Name,
			AccountType:  a.AccountType,
			Currency:     a.Currency,
			TrackingMode: a.TrackingMode,
			Group:        a.Group,
		})
	}
	return &AccountListResult{Accounts: infos}, nil
}
