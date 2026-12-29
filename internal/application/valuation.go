package application

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

type valuationMetadata struct {
	AsOfDate   *string `json:"asOfDate"`
	AsOfStatus string  `json:"asOfStatus"`
	ValueBasis string  `json:"valueBasis"`
}

type dailyAccount struct {
	AccountID                string           `json:"accountId"`
	AccountName              string           `json:"accountName"`
	AccountCurrency          string           `json:"accountCurrency"`
	BaseCurrency             string           `json:"baseCurrency"`
	FxRateToBase             json.Number      `json:"fxRateToBase"`
	TotalValue               json.Number      `json:"totalValue"`
	TotalValueBase           json.Number      `json:"totalValueBase"`
	DayGainLossAmount        *json.Number     `json:"dayGainLossAmount"`
	DayGainLossBase          *portfolio.Money `json:"dayGainLossBase"`
	DayReturn                *string          `json:"dayReturn"`
	DayReturnMethod          string           `json:"dayReturnMethod"`
	DayReturnPercentModDietz *string          `json:"dayReturnPercentModDietz"`
	PerformanceStatus        string           `json:"performanceStatus"`
	Warnings                 []string         `json:"warnings"`
}

// DailyGainLoss reports stored account valuations and explicitly dated performance.
type DailyGainLoss struct {
	reportScope
	valuationMetadata
	TotalDayGainLoss    *portfolio.DualMoney      `json:"totalDayGainLoss"`
	TotalDayGainLossPct *string                   `json:"totalDayGainLossPct"`
	TotalValue          portfolio.DualMoney       `json:"totalValue"`
	Accounts            []dailyAccount            `json:"accounts"`
	Performance         *PerformanceSummaryResult `json:"performance"`
}

func (s *PortfolioService) GetDailyGainLoss(ctx context.Context) (*DailyGainLoss, error) {
	scope, err := s.reportingContext(ctx)
	if err != nil {
		return nil, err
	}
	period := scope.previousDays(1)
	performance, err := s.dailyPerformance(ctx, scope, scope.ids, period)
	if err != nil {
		return nil, fmt.Errorf("get daily portfolio performance: %w", err)
	}
	result := &DailyGainLoss{
		reportScope: scope.reportScope, Performance: performance, Accounts: make([]dailyAccount, 0, len(scope.accounts)),
		valuationMetadata:   valuationMetadata{ValueBasis: "stored_account_valuations", AsOfStatus: "unavailable"},
		TotalDayGainLossPct: performance.PeriodReturn,
	}
	if performance.PeriodGain != nil {
		result.TotalDayGainLoss = &portfolio.DualMoney{Base: *performance.PeriodGain, Local: *performance.PeriodGain}
	}

	var values moneySum
	for _, account := range scope.accounts {
		row, err := s.repo.GetAccountValuation(ctx, account.ID, period.End)
		if err != nil {
			return nil, fmt.Errorf("get daily account valuation: %w", err)
		}
		if row.ValueStatus != "complete" || row.BaseCurrency != scope.BaseCurrency || row.AccountCurrency != account.Currency {
			return nil, fmt.Errorf("daily account valuation is incomplete or has inconsistent currencies")
		}
		rate, err := requiredNumber(row.FxRateToBase, "fxRateToBase")
		if err != nil || rate <= 0 || (row.AccountCurrency == row.BaseCurrency && rate != 1) {
			return nil, fmt.Errorf("daily account valuation has missing or invalid fxRateToBase")
		}
		if err := values.add(row.TotalValue, row.TotalValueBase, row.AccountCurrency, "account totalValue"); err != nil {
			return nil, err
		}

		accountPerf := performance
		if len(scope.ids) != 1 {
			accountPerf, err = s.dailyPerformance(ctx, scope, []string{account.ID}, period)
			if err != nil {
				return nil, fmt.Errorf("get daily performance for account: %w", err)
			}
		}
		detail := dailyAccount{
			AccountID: account.ID, AccountName: account.Name, AccountCurrency: account.Currency, BaseCurrency: scope.BaseCurrency,
			FxRateToBase: row.FxRateToBase, TotalValue: row.TotalValue, TotalValueBase: row.TotalValueBase,
			DayGainLossBase: accountPerf.PeriodGain, DayReturn: accountPerf.PeriodReturn, DayReturnMethod: accountPerf.ReturnMethod,
			PerformanceStatus: accountPerf.Status, Warnings: accountPerf.Warnings,
		}
		if accountPerf.PeriodGain != nil && account.Currency == scope.BaseCurrency {
			detail.DayGainLossAmount = &accountPerf.PeriodGain.Amount
		}
		result.Accounts = append(result.Accounts, detail)
	}
	if len(result.Accounts) > 0 {
		result.AsOfDate, result.AsOfStatus = &period.End, "dateOnly"
	}
	result.TotalValue = values.money(scope.BaseCurrency)
	return result, nil
}

func (s *PortfolioService) dailyPerformance(ctx context.Context, scope reportingContext, ids []string, period dateRange) (*PerformanceSummaryResult, error) {
	result, err := s.performance(ctx, scope, ids, period)
	if err != nil {
		return nil, err
	}
	if result.Status != "unavailable" && (*result.StartDate != period.Start || *result.EndDate != period.End) {
		return nil, fmt.Errorf("daily performance covers %s to %s instead of %s to %s", *result.StartDate, *result.EndDate, period.Start, period.End)
	}
	return result, nil
}

// PeriodChange is an overview's historical period, distinct from its current holdings.
type PeriodChange struct {
	Gain            *portfolio.Money `json:"gain"`
	GainPct         *string          `json:"gainPct"`
	ReturnMethod    string           `json:"returnMethod"`
	ReturnUnit      string           `json:"returnUnit"`
	GainBasis       string           `json:"gainBasis"`
	StartDate       *string          `json:"startDate"`
	EndDate         *string          `json:"endDate"`
	RequestedPeriod dateRange        `json:"requestedPeriod"`
	Status          string           `json:"status"`
	DataQuality     string           `json:"dataQuality"`
	Warnings        []string         `json:"warnings"`
}

func periodChange(perf *PerformanceSummaryResult) *PeriodChange {
	return &PeriodChange{
		Gain: perf.PeriodGain, GainPct: perf.PeriodReturn, ReturnMethod: perf.ReturnMethod, ReturnUnit: perf.ReturnUnit,
		GainBasis: perf.GainBasis, StartDate: perf.StartDate, EndDate: perf.EndDate, RequestedPeriod: perf.RequestedPeriod,
		Status: perf.Status, DataQuality: perf.DataQuality, Warnings: perf.Warnings,
	}
}

// PortfolioOverview reports the live holdings view along with dated performance.
type PortfolioOverview struct {
	reportScope
	valuationMetadata
	TotalMarketValue  portfolio.DualMoney  `json:"totalMarketValue"`
	TotalCostBasis    *portfolio.DualMoney `json:"totalCostBasis"`
	TotalGainLoss     *portfolio.DualMoney `json:"totalGainLoss"`
	TotalGainLossPct  *string              `json:"totalGainLossPct"`
	TotalDayChange    *portfolio.DualMoney `json:"totalDayChange"`
	TotalDayChangePct *string              `json:"totalDayChangePct"`
	DayChangeBasis    string               `json:"dayChangeBasis"`
	WeekChange        *PeriodChange        `json:"weekChange"`
	MonthChange       *PeriodChange        `json:"monthChange"`
	HoldingsCount     int                  `json:"holdingsCount"`
	Warnings          []string             `json:"warnings"`
}

func (s *PortfolioService) GetPortfolioOverview(ctx context.Context) (*PortfolioOverview, error) {
	scope, err := s.reportingContext(ctx)
	if err != nil {
		return nil, err
	}
	holdings, err := s.activeHoldings(ctx, scope.accounts)
	if err != nil {
		return nil, fmt.Errorf("get holdings: %w", err)
	}
	overview, err := summarizeHoldings(scope.reportScope, holdings)
	if err != nil {
		return nil, err
	}
	week, err := s.performance(ctx, scope, scope.ids, scope.previousDays(7))
	if err != nil {
		return nil, fmt.Errorf("get 7-day performance: %w", err)
	}
	month, err := s.performance(ctx, scope, scope.ids, scope.previousDays(30))
	if err != nil {
		return nil, fmt.Errorf("get 30-day performance: %w", err)
	}
	overview.WeekChange, overview.MonthChange = periodChange(week), periodChange(month)
	return overview, nil
}

func summarizeHoldings(scope reportScope, holdings []portfolio.Holding) (*PortfolioOverview, error) {
	overview := &PortfolioOverview{
		reportScope: scope, HoldingsCount: len(holdings), Warnings: []string{},
		valuationMetadata: valuationMetadata{ValueBasis: "latest_holdings_market_value", AsOfStatus: "unavailable"},
		DayChangeBasis:    "holdings_quote_change",
	}
	var market, cost, gain, change, previous moneySum
	var dated int
	mixedDates, date := false, ""
	for _, h := range holdings {
		if h.BaseCurrency != scope.BaseCurrency || h.LocalCurrency == "" {
			return nil, fmt.Errorf("holding has missing or inconsistent currencies")
		}
		if err := market.add(h.MarketValue.Local, h.MarketValue.Base, h.LocalCurrency, "marketValue"); err != nil {
			return nil, err
		}
		for _, item := range []struct {
			field string
			value portfolio.MoneyAmount
			total *moneySum
		}{
			{"costBasis", h.CostBasis, &cost}, {"unrealizedGain", h.UnrealizedGain, &gain},
			{"dayChange", h.DayChange, &change}, {"prevCloseValue", h.PrevCloseValue, &previous},
		} {
			if err := item.total.addOptional(item.value, h.LocalCurrency, item.field); err != nil {
				return nil, err
			}
		}
		if h.AsOfDate != "" {
			if _, err := time.Parse(time.DateOnly, h.AsOfDate); err != nil {
				return nil, fmt.Errorf("invalid holdings asOfDate")
			}
			mixedDates = mixedDates || (date != "" && date != h.AsOfDate)
			date = h.AsOfDate
			dated++
		}
	}

	switch {
	case mixedDates:
		overview.AsOfStatus = "mixedDates"
	case dated == len(holdings) && date != "":
		overview.AsOfDate, overview.AsOfStatus = &date, "dateOnly"
	}

	overview.TotalMarketValue = market.money(scope.BaseCurrency)
	overview.TotalCostBasis = cost.availableMoney(scope.BaseCurrency)
	overview.TotalGainLoss = gain.availableMoney(scope.BaseCurrency)
	overview.TotalDayChange = change.availableMoney(scope.BaseCurrency)
	for _, item := range []struct {
		unavailable bool
		field       string
	}{{cost.unavailable, "costBasis"}, {gain.unavailable, "unrealizedGain"}, {change.unavailable, "dayChange"}, {previous.unavailable, "prevCloseValue"}} {
		if item.unavailable {
			overview.Warnings = append(overview.Warnings, "At least one holding is missing "+item.field+".")
		}
	}
	var err error
	if !cost.unavailable && !gain.unavailable {
		overview.TotalGainLossPct, err = formattedPercent(gain.base.float64Value(), cost.base.float64Value())
		if err != nil {
			return nil, err
		}
	}
	if !previous.unavailable && !change.unavailable {
		overview.TotalDayChangePct, err = formattedPercent(change.base.float64Value(), previous.base.float64Value())
		if err != nil {
			return nil, err
		}
	}
	return overview, nil
}

// moneySum keeps a local total only while every amount uses the same local currency.
type moneySum struct {
	local, base   decimalTotal
	localCurrency string
	mixed         bool
	unavailable   bool
}

func (s *moneySum) addOptional(amount portfolio.MoneyAmount, currency, field string) error {
	if amount.Local == "" || amount.Base == "" {
		s.unavailable = true
		if amount.Local != "" {
			_, err := requiredNumber(amount.Local, field+".local")
			return err
		}
		if amount.Base != "" {
			_, err := requiredNumber(amount.Base, field+".base")
			return err
		}
		return nil
	}
	return s.add(amount.Local, amount.Base, currency, field)
}

func (s *moneySum) add(local, base json.Number, currency, field string) error {
	if s.localCurrency == "" {
		s.localCurrency = currency
	}
	s.mixed = s.mixed || s.localCurrency != currency
	if !s.mixed {
		if err := s.local.add(local, field+".local"); err != nil {
			return err
		}
	} else if _, err := requiredNumber(local, field+".local"); err != nil {
		return err
	}
	return s.base.add(base, field+".base")
}

// decimalTotal keeps the exact finite decimal received from Wealthfolio.
type decimalTotal struct {
	big.Rat
}

func (s *decimalTotal) add(amount json.Number, field string) error {
	if _, err := requiredNumber(amount, field); err != nil {
		return err
	}
	// Bound exponent expansion before parsing a decimal written in scientific notation.
	if i := strings.IndexAny(amount.String(), "eE"); i >= 0 {
		exponent, err := strconv.Atoi(amount.String()[i+1:])
		if err != nil || exponent < -324 || exponent > 308 {
			return fmt.Errorf("%s exponent is outside the supported numeric range", field)
		}
	}
	var decimal big.Rat
	if _, ok := decimal.SetString(amount.String()); !ok {
		return fmt.Errorf("%s is not a supported decimal", field)
	}
	s.Add(&s.Rat, &decimal)
	if math.IsInf(s.float64Value(), 0) {
		return fmt.Errorf("%s aggregate is outside the supported numeric range", field)
	}
	return nil
}

func (s *decimalTotal) float64Value() float64 {
	value, _ := s.Float64()
	return value
}

func (s *decimalTotal) number() json.Number {
	scale, _ := s.FloatPrec()
	return json.Number(s.FloatString(scale))
}

func (s *moneySum) availableMoney(base string) *portfolio.DualMoney {
	if s.unavailable {
		return nil
	}
	money := s.money(base)
	return &money
}

func (s *moneySum) money(base string) portfolio.DualMoney {
	baseMoney := portfolio.Money{Amount: s.base.number(), Currency: base}
	localMoney := baseMoney
	if !s.mixed && s.localCurrency != "" {
		localMoney = portfolio.Money{Amount: s.local.number(), Currency: s.localCurrency}
	}
	return portfolio.DualMoney{Base: baseMoney, Local: localMoney}
}
