package portfolio

import (
	"context"
	"errors"
)

// ErrAccountValuationNotFound identifies an explicitly empty history response for an exact date.
// Malformed, duplicate or mismatched records must not use this sentinel.
var ErrAccountValuationNotFound = errors.New("account valuation not found")

// Repository defines the port for accessing portfolio data from external sources.
type Repository interface {
	// GetAccounts retrieves all active investment accounts.
	GetAccounts(ctx context.Context) ([]Account, error)

	// GetAllHoldings retrieves all holdings across all accounts.
	GetAllHoldings(ctx context.Context) ([]Holding, error)

	// GetScopedHoldings retrieves positions aggregated after Wealthfolio applies the explicit account scope.
	GetScopedHoldings(ctx context.Context, accountIDs []string) ([]Holding, error)

	// GetHoldingsByAccount retrieves holdings for a specific account.
	GetHoldingsByAccount(ctx context.Context, accountID string) ([]Holding, error)

	// GetSettings retrieves the reporting currency and valuation timezone.
	GetSettings(ctx context.Context) (Settings, error)

	// GetAccountValuation retrieves the stored valuation for the exact requested date.
	GetAccountValuation(ctx context.Context, accountID, date string) (AccountValuation, error)

	// GetPerformance retrieves base-currency metrics for an explicit account scope and calendar range.
	GetPerformance(ctx context.Context, accountIDs []string, startDate, endDate string) (Performance, error)

	// GetQuoteHistory retrieves historical price quotes for a given symbol.
	GetQuoteHistory(ctx context.Context, symbol string) ([]QuoteRecord, error)

	// SearchActivities searches activities with pagination and filters.
	// pageSize controls how many records to return, page is 0-based.
	SearchActivities(ctx context.Context, page, pageSize int, accountIDs []string, activityTypes []string) (*ActivitySearchResult, error)

	// RefreshPortfolio requests an update and observes its shared event stream.
	RefreshPortfolio(ctx context.Context) (RefreshResult, error)
}
