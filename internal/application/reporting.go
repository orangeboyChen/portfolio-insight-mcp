package application

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

const reportingScope = "active_non_archived_investment_and_cash_accounts"

type reportScope struct {
	Scope             string `json:"scope"`
	AccountCount      int    `json:"accountCount"`
	BaseCurrency      string `json:"baseCurrency"`
	ValuationTimezone string `json:"valuationTimezone"`
}

type dateRange struct {
	Start string `json:"startDate"`
	End   string `json:"endDate"`
}

type reportingContext struct {
	reportScope
	accounts []portfolio.Account
	ids      []string
	cutoff   time.Time
}

func (s *PortfolioService) reportingContext(ctx context.Context) (reportingContext, error) {
	settings, err := s.repo.GetSettings(ctx)
	if err != nil {
		return reportingContext{}, fmt.Errorf("get Wealthfolio settings: %w", err)
	}
	if strings.TrimSpace(settings.BaseCurrency) == "" || settings.Timezone == nil {
		return reportingContext{}, fmt.Errorf("missing base currency or timezone in Wealthfolio settings")
	}
	zone := strings.TrimSpace(*settings.Timezone)
	if zone == "" {
		// Wealthfolio uses UTC when its timezone is unset.
		zone = "UTC"
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return reportingContext{}, fmt.Errorf("invalid Wealthfolio valuation timezone %q", zone)
	}
	cutoff := s.now().In(loc).AddDate(0, 0, -1)
	accounts, err := s.repo.GetAccounts(ctx)
	if err != nil {
		return reportingContext{}, fmt.Errorf("get report accounts: %w", err)
	}
	ids := make([]string, 0, len(accounts))
	for _, account := range accounts {
		ids = append(ids, account.ID)
	}
	return reportingContext{
		reportScope: reportScope{
			Scope: reportingScope, AccountCount: len(accounts),
			BaseCurrency: settings.BaseCurrency, ValuationTimezone: zone,
		},
		accounts: accounts, ids: ids, cutoff: cutoff,
	}, nil
}

func (r reportingContext) previousDays(days int) dateRange {
	return dateRange{Start: r.cutoff.AddDate(0, 0, -days).Format(time.DateOnly), End: r.cutoff.Format(time.DateOnly)}
}

// PerformanceSummaryResult exposes the actual Wealthfolio period and normalized percentages.
type PerformanceSummaryResult struct {
	reportScope
	Currency         string                   `json:"currency"`
	RequestedPeriod  dateRange                `json:"requestedPeriod"`
	StartDate        *string                  `json:"startDate"`
	EndDate          *string                  `json:"endDate"`
	PeriodGain       *portfolio.Money         `json:"periodGain"`
	PeriodReturn     *string                  `json:"periodReturn"`
	AnnualizedReturn *string                  `json:"annualizedReturn"`
	CumulativeTWR    *string                  `json:"cumulativeTwr"`
	AnnualizedTWR    *string                  `json:"annualizedTwr"`
	Volatility       *string                  `json:"volatility"`
	MaxDrawdown      *string                  `json:"maxDrawdown"`
	ReturnMethod     string                   `json:"returnMethod"`
	ReturnUnit       string                   `json:"returnUnit"`
	GainBasis        string                   `json:"gainBasis"`
	Status           string                   `json:"status"`
	DataQuality      string                   `json:"dataQuality"`
	Warnings         []string                 `json:"warnings"`
	ReturnViews      map[string]returnPercent `json:"returnViews,omitempty"`
}

type returnPercent struct {
	Period            *string `json:"period"`
	Annualized        *string `json:"annualized"`
	UnavailableReason string  `json:"unavailableReason,omitempty"`
}

func (s *PortfolioService) GetPerformanceSummary(ctx context.Context, startDate, endDate string) (*PerformanceSummaryResult, error) {
	scope, err := s.reportingContext(ctx)
	if err != nil {
		return nil, err
	}
	if endDate == "" {
		endDate = scope.cutoff.Format(time.DateOnly)
	}
	end, err := time.Parse(time.DateOnly, endDate)
	if err != nil || endDate > scope.cutoff.Format(time.DateOnly) {
		return nil, fmt.Errorf("endDate must be YYYY-MM-DD and on or before the last completed Wealthfolio calendar day")
	}
	if startDate == "" {
		startDate = end.AddDate(-1, 0, 0).Format(time.DateOnly)
	}
	if _, err := time.Parse(time.DateOnly, startDate); err != nil || startDate >= endDate {
		return nil, fmt.Errorf("startDate must be YYYY-MM-DD and precede endDate")
	}
	return s.performance(ctx, scope, scope.ids, dateRange{Start: startDate, End: endDate})
}

func (s *PortfolioService) performance(ctx context.Context, scope reportingContext, ids []string, period dateRange) (*PerformanceSummaryResult, error) {
	result := &PerformanceSummaryResult{
		reportScope: scope.reportScope, Currency: scope.BaseCurrency, RequestedPeriod: period,
		ReturnMethod: "unavailable", ReturnUnit: "percent", Status: "unavailable", GainBasis: "unavailable",
	}
	result.AccountCount = len(ids)
	if len(ids) == 0 {
		result.DataQuality = "noData"
		result.Warnings = []string{"No eligible accounts in scope."}
		return result, nil
	}

	perf, err := s.repo.GetPerformance(ctx, ids, period.Start, period.End)
	if err != nil {
		return nil, err
	}
	if perf.Currency != scope.BaseCurrency {
		return nil, fmt.Errorf("performance currency %q differs from Wealthfolio base currency %q", perf.Currency, scope.BaseCurrency)
	}
	switch perf.Quality {
	case "ok", "partial", "noData", "notApplicable":
		result.DataQuality = perf.Quality
	default:
		return nil, fmt.Errorf("unknown Wealthfolio performance quality %q", perf.Quality)
	}

	result.Warnings = append([]string{}, perf.Warnings...)
	switch perf.GainStatus {
	case "complete":
		if _, err := requiredNumber(perf.Gain, "summary.amount"); err != nil {
			return nil, err
		}
		result.PeriodGain = &portfolio.Money{Currency: perf.Currency, Amount: perf.Gain}
		result.GainBasis = perf.GainBasis
		if result.GainBasis == "" {
			return nil, fmt.Errorf("complete performance gain is missing its basis")
		}
	case "unavailable":
		if perf.Gain != "" {
			return nil, fmt.Errorf("unavailable performance gain contains an amount")
		}
		result.Warnings = append(result.Warnings, "Wealthfolio did not provide period gain.")
	default:
		return nil, fmt.Errorf("unknown Wealthfolio performance amount status %q", perf.GainStatus)
	}

	var convErr error
	toPercent := func(n json.Number, field string) *string {
		if n == "" || convErr != nil {
			return nil
		}
		var value float64
		value, convErr = requiredNumber(n, field)
		if convErr != nil {
			return nil
		}
		var percent *string
		percent, convErr = formattedPercent(value, 1)
		return percent
	}
	result.ReturnViews = make(map[string]returnPercent)
	for _, pair := range []struct {
		method string
		view   portfolio.ReturnView
	}{{"timeWeighted", perf.TWR}, {"moneyWeighted", perf.MoneyWeighted}, {perf.ValueReturnMethod, perf.ValueReturn}} {
		view := returnPercent{
			Period:            toPercent(pair.view.Period, pair.method+".period"),
			Annualized:        toPercent(pair.view.Annualized, pair.method+".annualized"),
			UnavailableReason: pair.view.UnavailableReason,
		}
		result.ReturnViews[pair.method] = view
		if result.PeriodReturn == nil && view.Period != nil {
			result.PeriodReturn, result.AnnualizedReturn, result.ReturnMethod = view.Period, view.Annualized, pair.method
		}
	}
	result.CumulativeTWR = result.ReturnViews["timeWeighted"].Period
	result.AnnualizedTWR = result.ReturnViews["timeWeighted"].Annualized
	result.Volatility = toPercent(perf.Volatility, "risk.volatility")
	result.MaxDrawdown = toPercent(perf.MaxDrawdown, "risk.maxDrawdown")
	if convErr != nil {
		return nil, convErr
	}
	if result.PeriodReturn == nil {
		result.Warnings = append(result.Warnings, "Wealthfolio did not provide a period return.")
	}
	if perf.StartDate != "" && perf.EndDate != "" {
		if err := validPerformanceDates(perf.StartDate, perf.EndDate, period); err != nil {
			return nil, err
		}
		result.StartDate, result.EndDate = &perf.StartDate, &perf.EndDate
	} else if result.PeriodGain != nil || result.PeriodReturn != nil {
		return nil, fmt.Errorf("reported performance is missing its effective period")
	}
	if result.PeriodGain != nil || result.PeriodReturn != nil {
		result.Status = "partial"
		exactPeriod := perf.StartDate == period.Start && perf.EndDate == period.End
		if !exactPeriod {
			result.Warnings = append(result.Warnings, "Wealthfolio measured a shorter period than requested.")
		}
		if exactPeriod && result.PeriodGain != nil && result.PeriodReturn != nil && perf.Quality == "ok" {
			result.Status = "available"
		}
	}
	return result, nil
}

func validPerformanceDates(start, end string, requested dateRange) error {
	_, startErr := time.Parse(time.DateOnly, start)
	_, endErr := time.Parse(time.DateOnly, end)
	if startErr != nil || endErr != nil || start > end || start < requested.Start || end > requested.End {
		return fmt.Errorf("invalid Wealthfolio performance period %q to %q for requested %s to %s", start, end, requested.Start, requested.End)
	}
	return nil
}

func requiredNumber(n json.Number, field string) (float64, error) {
	value, err := n.Float64()
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("%s is missing or is not a finite decimal", field)
	}
	return value, nil
}

func formattedPercent(numerator, denominator float64) (*string, error) {
	if denominator <= 0 {
		return nil, nil
	}
	value := numerator / denominator * 100
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("percentage is outside the supported numeric range")
	}
	formatted := strconv.FormatFloat(value, 'f', 4, 64)
	return &formatted, nil
}
