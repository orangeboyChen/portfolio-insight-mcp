package portfolio

import "encoding/json"

// Money represents a monetary amount with its currency code.
type Money struct {
	Amount   json.Number `json:"amount"`
	Currency string      `json:"currency"`
}

// DualMoney holds a value expressed in both local (asset) and base (portfolio) currencies.
type DualMoney struct {
	Local Money `json:"local"`
	Base  Money `json:"base"`
}

// MoneyAmount represents a monetary value in both local and base currencies.
type MoneyAmount struct {
	Local json.Number `json:"local"`
	Base  json.Number `json:"base"`
}

// Instrument represents a financial instrument (stock, ETF, fund, etc.).
type Instrument struct {
	ID            string `json:"id"`
	Symbol        string `json:"symbol"`
	Name          string `json:"name"`
	Currency      string `json:"currency"`
	AssetClass    string `json:"assetClass"`
	AssetSubClass string `json:"assetSubClass"`
}

// Holding represents a single position in a portfolio.
type Holding struct {
	ID                string      `json:"id"`
	AccountID         string      `json:"accountId"`
	HoldingType       string      `json:"holdingType"`
	Instrument        Instrument  `json:"instrument"`
	LocalCurrency     string      `json:"localCurrency"`
	BaseCurrency      string      `json:"baseCurrency"`
	Quantity          json.Number `json:"quantity"`
	Price             json.Number `json:"price"`
	MarketValue       MoneyAmount `json:"marketValue"`
	CostBasis         MoneyAmount `json:"costBasis"`
	DayChange         MoneyAmount `json:"dayChange"`
	DayChangePct      json.Number `json:"dayChangePct"`
	PrevCloseValue    MoneyAmount `json:"prevCloseValue"`
	UnrealizedGain    MoneyAmount `json:"unrealizedGain"`
	UnrealizedGainPct json.Number `json:"unrealizedGainPct"`
	TotalGain         MoneyAmount `json:"totalGain"`
	TotalGainPct      json.Number `json:"totalGainPct"`
	Weight            json.Number `json:"weight"`
	AsOfDate          string      `json:"asOfDate"`
	SourceAccountIDs  []string    `json:"sourceAccountIds"`
}

// Account represents a brokerage/investment account.
type Account struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	AccountType  string `json:"accountType"`
	Currency     string `json:"currency"`
	IsActive     *bool  `json:"isActive"`
	IsArchived   *bool  `json:"isArchived"`
	TrackingMode string `json:"trackingMode"`
	Group        string `json:"group,omitempty"`
	PlatformID   string `json:"platformId,omitempty"`
}

// Settings contains the Wealthfolio reporting currency and valuation timezone.
type Settings struct {
	BaseCurrency string  `json:"baseCurrency"`
	Timezone     *string `json:"timezone"`
}

// AccountValuation is the stored Wealthfolio valuation for a calendar date.
type AccountValuation struct {
	AccountID       string      `json:"accountId"`
	AccountCurrency string      `json:"accountCurrency"`
	BaseCurrency    string      `json:"baseCurrency"`
	ValuationDate   string      `json:"valuationDate"`
	ValueStatus     string      `json:"valueStatus"`
	TotalValue      json.Number `json:"totalValue"`
	TotalValueBase  json.Number `json:"totalValueBase"`
	FxRateToBase    json.Number `json:"fxRateToBase"`
}

// ReturnView holds a Wealthfolio decimal return ratio and its availability.
type ReturnView struct {
	Period            json.Number `json:"period"`
	Annualized        json.Number `json:"annualized"`
	UnavailableReason string      `json:"unavailableReason"`
}

// Performance is the normalized result of Wealthfolio's performance summary API.
type Performance struct {
	Currency          string
	StartDate         string
	EndDate           string
	Gain              json.Number
	GainBasis         string
	GainStatus        string
	Quality           string
	Warnings          []string
	TWR               ReturnView
	MoneyWeighted     ReturnView
	ValueReturn       ReturnView
	ValueReturnMethod string
	Volatility        json.Number
	MaxDrawdown       json.Number
}

// QuoteRecord represents a single historical price quote.
type QuoteRecord struct {
	ID        string      `json:"id"`
	AssetID   string      `json:"assetId"`
	Timestamp string      `json:"timestamp"`
	Close     json.Number `json:"close"`
	AdjClose  json.Number `json:"adjclose"`
}

// Activity represents a single investment activity (buy, sell, dividend, etc.).
type Activity struct {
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
	Symbol          string      `json:"symbol"`
	SymbolName      string      `json:"symbolName"`
	InstrumentType  string      `json:"instrumentType,omitempty"`
	Comment         string      `json:"comment,omitempty"`
}

// ActivitySearchResult holds paginated activity search results.
type ActivitySearchResult struct {
	Activities []Activity `json:"activities"`
	TotalCount int        `json:"totalCount"`
}

// QuoteHistoryResult holds historical price quotes for one or more symbols within a date range.
type QuoteHistoryResult struct {
	Symbol    string        `json:"symbol"`
	Currency  string        `json:"currency"`
	Quotes    []QuoteRecord `json:"quotes"`
	StartDate string        `json:"startDate"`
	EndDate   string        `json:"endDate"`
}

// HoldingDetail is an enriched holding record exposed via MCP,
// designed to provide sufficient context for downstream agents.
type HoldingDetail struct {
	AccountName    string    `json:"accountName"`
	Symbol         string    `json:"symbol"`
	Name           string    `json:"name"`
	AssetClass     string    `json:"assetClass"`
	LocalCurrency  string    `json:"localCurrency"`
	BaseCurrency   string    `json:"baseCurrency"`
	Quantity       string    `json:"quantity"`
	Price          string    `json:"price"`
	MarketValue    DualMoney `json:"marketValue"`
	CostBasis      DualMoney `json:"costBasis"`
	DayChange      DualMoney `json:"dayChange"`
	DayChangePct   string    `json:"dayChangePct"`
	WeekChangePct  string    `json:"weekChangePct,omitempty"`
	MonthChangePct string    `json:"monthChangePct,omitempty"`
	TotalGain      DualMoney `json:"totalGain"`
	TotalGainPct   string    `json:"totalGainPct"`
	Weight         string    `json:"weight"`
	AsOfDate       string    `json:"asOfDate"`
}

// RefreshResult separates request acceptance from the uncorrelated SSE observation.
type RefreshResult struct {
	Status           string `json:"status"`
	CompletionStatus string `json:"completionStatus"`
	Observation      string `json:"observation"`
}
