package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/application"
	"github.com/orangeboyChen/portfolio-insight-mcp/internal/infrastructure/wealthfolio"
)

type fixture struct {
	legacy        bool
	mixedScope    bool
	depositOnly   bool
	cashBase      string
	stockChange   string
	valuationFX   string
	valueStatus   string
	noValuation   bool
	cryptoHistory string
	onlyCrypto    bool
	periodAmount  string
	gainStatus    string
	gainBasis     *string
	rawReturns    string
	rawPeriod     string
	quality       string
	periodCode    int
	currency      string
	shortWindow   bool
	mixedDates    bool
	empty         bool
	extraHolding  bool
	nullHoldings  bool
	badAccount    bool
	refreshStatus int
}

const fixtureAccounts = `[
  {"id":"cash","name":"Euro cash","accountType":"CASH","currency":"EUR","isActive":true,"isArchived":false},
  {"id":"broker","name":"Broker","accountType":"SECURITIES","currency":"CAD","isActive":true,"isArchived":false},
  {"id":"old","accountType":"SECURITIES","currency":"CAD","isActive":true,"isArchived":true},
  {"id":"hidden","accountType":"SECURITIES","currency":"CAD","isActive":false,"isArchived":false},
  {"id":"credit","accountType":"CREDIT_CARD","currency":"CAD","isActive":true,"isArchived":false}
]`

func (f fixture) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	subscribed := make(chan struct{})
	triggered := make(chan struct{})
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/auth/status":
			_, _ = fmt.Fprint(w, `{"requiresPassword":false}`)
		case "GET /api/v1/settings":
			_, _ = fmt.Fprint(w, `{"baseCurrency":"CAD","timezone":"UTC"}`)
		case "GET /api/v1/accounts":
			if r.URL.Query().Get("includeArchived") != "false" {
				t.Error("accounts request must exclude archived accounts")
			}
			switch {
			case f.mixedScope || f.depositOnly:
				_, _ = fmt.Fprint(w, `[
				  {"id":"broker","name":"A","accountType":"SECURITIES","currency":"CAD","isActive":true,"isArchived":false},
				  {"id":"hidden","name":"B","accountType":"SECURITIES","currency":"CAD","isActive":false,"isArchived":false}
				]`)
			case f.cryptoHistory != "":
				mode := "TRANSACTIONS"
				if f.cryptoHistory == "holdingsMode" {
					mode = "HOLDINGS"
				}
				account := fmt.Sprintf(`{"id":"crypto","name":"Crypto","accountType":"CRYPTOCURRENCY","currency":"CAD","trackingMode":%q,"isActive":true,"isArchived":false}`, mode)
				if f.onlyCrypto {
					_, _ = fmt.Fprintf(w, "[%s]", account)
				} else {
					_, _ = fmt.Fprintf(w, "%s,%s]", strings.TrimSuffix(fixtureAccounts, "]"), account)
				}
			case f.empty:
				_, _ = fmt.Fprint(w, "[]")
			case f.badAccount:
				_, _ = fmt.Fprint(w, `[{"id":"cash","accountType":"CASH","isActive":true}]`)
			default:
				_, _ = fmt.Fprint(w, fixtureAccounts)
			}
		case "GET /api/v1/valuations/history":
			f.valuation(t, w, r)
		case "POST /api/v1/holdings/query":
			f.holdings(t, w, r)
		case "POST /api/v1/activities/search":
			var body struct {
				Page               int
				PageSize           int
				AccountIDFilter    []string
				ActivityTypeFilter []string
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body.Page != 0 || body.PageSize != 1 || strings.Join(body.AccountIDFilter, ",") != "crypto" || len(body.ActivityTypeFilter) != 0 {
				t.Errorf("unexpected empty account activity probe: %+v", body)
			}
			switch f.cryptoHistory {
			case "activities":
				_, _ = fmt.Fprint(w, `{"data":[{"id":"old","accountId":"crypto"}],"meta":{"totalRowCount":1}}`)
			case "missingActivityCount":
				_, _ = fmt.Fprint(w, `{"data":[],"meta":{}}`)
			case "nullActivityRows":
				_, _ = fmt.Fprint(w, `{"data":null,"meta":{"totalRowCount":0}}`)
			default:
				_, _ = fmt.Fprint(w, `{"data":[],"meta":{"totalRowCount":0}}`)
			}

		case "GET /api/v1/market-data/quotes/history":
			_, _ = fmt.Fprint(w, "[]")
		case "POST /api/v1/performance/summary":
			f.performance(t, w, r)
		case "GET /api/v1/events/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			close(subscribed)
			w.(http.Flusher).Flush()
			select {
			case <-triggered:
				_, _ = fmt.Fprint(w, "event: market:sync-start\ndata: null\n\nevent: market:sync-complete\ndata: {\"failed_syncs\":[]}\n\nevent: portfolio:update-start\ndata: null\n\nevent: portfolio:update-complete\ndata: null\n\n")
			case <-r.Context().Done():
			}
		case "POST /api/v1/portfolio/update":
			select {
			case <-subscribed:
			default:
				t.Error("refresh POST arrived before the SSE subscription")
			}
			close(triggered)
			if f.refreshStatus != 0 {
				w.WriteHeader(f.refreshStatus)
			} else {
				w.WriteHeader(http.StatusAccepted)
			}
		default:
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func (f fixture) valuation(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	query := r.URL.Query()
	if f.noValuation {
		_, _ = fmt.Fprint(w, "[]")
		return
	}
	date := query.Get("endDate")
	if query.Get("accountId") == "crypto" && f.cryptoHistory != "" {
		end := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
		start := time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly)
		if query.Get("startDate") != date || (date != end && date != start) {
			t.Errorf("unexpected crypto valuation range: %s", query.Encode())
		}
		row := fmt.Sprintf(`{"accountId":"crypto","valuationDate":%q,"accountCurrency":"CAD","baseCurrency":"CAD","valueStatus":"complete","totalValue":1,"totalValueBase":1,"fxRateToBase":1}`, date)
		switch {
		case f.cryptoHistory == "duplicates":
			_, _ = fmt.Fprintf(w, "[%s,%s]", row, row)
		case f.cryptoHistory == "wrongDate":
			_, _ = fmt.Fprint(w, `[{"accountId":"crypto","valuationDate":"2000-01-01"}]`)
		case f.cryptoHistory == "nullValuations":
			_, _ = fmt.Fprint(w, "null")
		case f.cryptoHistory == "opening" && date == start:
			_, _ = fmt.Fprintf(w, "[%s]", row)
		default:
			_, _ = fmt.Fprint(w, "[]")
		}
		return
	}
	if query.Get("startDate") != date || date != time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly) {
		t.Errorf("unexpected historical valuation range: %s", query.Encode())
	}
	id := query.Get("accountId")
	currency, local, base, fx := "CAD", "40", "40", "1"
	if id == "cash" {
		currency, local, base, fx = "EUR", "60", "88", "1.5"
	} else if id != "broker" {
		t.Errorf("valuation request included account %q outside scope", id)
	}
	if f.depositOnly {
		local, base = "175", "175"
	}
	if f.valuationFX != "" {
		fx = f.valuationFX
	}
	status := "complete"
	if f.valueStatus != "" {
		status = f.valueStatus
	}
	_, _ = fmt.Fprintf(w, `[{"accountId":%q,"valuationDate":%q,"accountCurrency":%q,"baseCurrency":"CAD",
		"valueStatus":%q,"totalValue":%s,"totalValueBase":%s,"fxRateToBase":%s}]`,
		id, date, currency, status, local, base, fx)
}

func (f fixture) holdings(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var body struct {
		Filter struct {
			Type       string
			AccountID  string
			AccountIDs []string
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	id := body.Filter.AccountID
	if id == "crypto" && f.cryptoHistory != "" {
		if body.Filter.Type != "account" {
			t.Errorf("wrong verification holding scope: %+v", body.Filter)
		}
		if f.cryptoHistory == "holdings" {
			_, _ = fmt.Fprint(w, `[{"id":"position","accountId":"crypto"}]`)
		} else {
			_, _ = fmt.Fprint(w, "[]")
		}
		return
	}
	if body.Filter.Type == "accounts" {
		if strings.Join(body.Filter.AccountIDs, ",") != "cash,broker" {
			t.Errorf("unexpected grouped holding scope: %+v", body.Filter)
		}
		_, _ = fmt.Fprint(w, `[{"id":"aggregate","accountId":"aggregate","sourceAccountIds":["cash","broker"],
			"instrument":{"id":"symbol-1","symbol":"TEST","assetClass":"Equity"},"weight":"1",
			"baseCurrency":"CAD","localCurrency":"CAD","marketValue":{"base":145,"local":145},
			"costBasis":{"base":140,"local":140}}]`)
		return
	}
	if f.mixedScope {
		// Wealthfolio's All selection includes inactive, non-archived accounts.
		// It merges A (100) and B (900) for the same symbol.
		if body.Filter.Type == "all" {
			t.Error("overview attempted to use the all-accounts aggregate")
			_, _ = fmt.Fprint(w, `[{"id":"same-symbol","instrument":{"symbol":"TEST"},
				"sourceAccountIds":["broker","hidden"],"baseCurrency":"CAD","localCurrency":"CAD",
				"marketValue":{"base":1000,"local":1000}}]`)
			return
		}
		if id != "broker" || body.Filter.Type != "account" {
			t.Errorf("wrong single-account scope: %+v", body.Filter)
		}
		_, _ = fmt.Fprint(w, `[{"id":"same-symbol","accountId":"broker","instrument":{"symbol":"TEST"},
			"baseCurrency":"CAD","localCurrency":"CAD","marketValue":{"base":100,"local":100}}]`)
		return
	}
	if body.Filter.Type != "account" || (id != "cash" && id != "broker") {
		t.Errorf("holdings filter includes wrong accounts: %+v", body.Filter)
	}
	switch {
	case f.nullHoldings:
		_, _ = fmt.Fprint(w, "null")
	case f.extraHolding:
		_, _ = fmt.Fprintf(w, `[{"id":"mixed","accountId":%q,"sourceAccountIds":["cash","old"]}]`, id)
	case id == "cash":
		base := f.cashBase
		if base == "" {
			base = "90"
		}
		date := "2026-01-02"
		if f.mixedDates {
			date = "2026-01-01"
		}
		_, _ = fmt.Fprintf(w, `[{"id":"position","holdingType":"cash","accountId":"cash","asOfDate":%q,
			"baseCurrency":"CAD","localCurrency":"EUR","marketValue":{"base":%s,"local":"60"},
			"costBasis":{"base":%s,"local":"60"},"unrealizedGain":{"base":0,"local":0},
			"dayChange":{"base":0,"local":0},"prevCloseValue":{"base":90,"local":60}}]`, date, base, base)
	default:
		change := f.stockChange
		if change == "" {
			change = `{"base":"5","local":"5"}`
		}
		_, _ = fmt.Fprintf(w, `[{"id":"position","accountId":"broker","asOfDate":"2026-01-02",
			"baseCurrency":"CAD","localCurrency":"CAD","marketValue":{"base":"55","local":"55"},
			"costBasis":{"base":"50","local":"50"},"unrealizedGain":{"base":"5","local":"5"},
			"dayChange":%s,"prevCloseValue":{"base":50,"local":50}}]`, change)
	}
}

func (f fixture) performance(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var body struct {
		ItemType  string
		StartDate string
		EndDate   string
		Filter    struct {
			Type       string
			AccountIDs []string
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	scope := strings.Join(body.Filter.AccountIDs, ",")
	if body.ItemType != "account" || body.Filter.Type != "accounts" || (scope != "cash,broker" && scope != "cash" && scope != "broker") {
		t.Errorf("unexpected performance scope: %+v", body)
	}
	if f.periodCode != 0 {
		w.WriteHeader(f.periodCode)
		return
	}
	end := body.EndDate
	if f.shortWindow {
		end = body.StartDate
	}
	amount, status, quality, currency, basis := "3.25", "complete", "ok", "CAD", "marketValue"
	if f.gainStatus != "" {
		status = f.gainStatus
	}
	if f.gainBasis != nil {
		basis = *f.gainBasis
	}
	if f.periodAmount != "" {
		amount = f.periodAmount
	}
	if f.quality != "" {
		quality = f.quality
	}
	if quality == "noData" {
		amount, status = "null", "unavailable"
	}
	if f.currency != "" {
		currency = f.currency
	}
	attribution := `{}`
	if f.depositOnly {
		amount = "0"
		attribution = `{"contributions":"75","income":"0","realizedPnl":"0","unrealizedPnlChange":"0"}`
	}
	returns := `{"twr":{"period":"0.0125","annualized":null},
		"moneyWeighted":{"period":"0.01","annualized":"0.2"},
		"returnOnCost":{"period":null,"unavailableReason":"Requires full history"}}`
	if f.depositOnly {
		returns = `{"twr":{"period":"0","annualized":null},"moneyWeighted":{"period":"0"},"returnOnCost":{"period":null}}`
	}
	if f.legacy {
		returns = `{"twr":null,"annualizedTwr":null,"irr":null,"annualizedIrr":null,
			"valueReturn":"0","annualizedValueReturn":null}`
	}
	if quality == "noData" {
		returns = `{"twr":null,"annualizedTwr":null,"irr":null,"annualizedIrr":null,"valueReturn":null}`
	}
	if f.rawReturns != "" {
		returns = f.rawReturns
	}
	period := fmt.Sprintf(`{"startDate":%q,"endDate":%q}`, body.StartDate, end)
	if f.rawPeriod != "" {
		period = f.rawPeriod
	}
	_, _ = fmt.Fprintf(w, `{"scope":{"id":"explicit","currency":%q},"period":%s,
		"summary":{"amount":%s,"amountStatus":%q,"basis":%q,"reasons":[]},
		"dataQuality":{"status":%q,"warnings":[],"notApplicableReasons":[]},
		"returns":%s,"risk":{"volatility":0,"maxDrawdown":"-0.0125"},"attribution":%s}`,
		currency, period, amount, status, basis, quality, returns, attribution)
}

func connectFixture(t *testing.T, f fixture) *mcp.ClientSession {
	t.Helper()
	upstream := httptest.NewServer(f.handler(t))
	t.Cleanup(upstream.Close)
	service := application.NewPortfolioService(wealthfolio.NewClient(upstream.URL, ""))
	server := httptest.NewServer(NewServer(service).httpHandler(""))
	t.Cleanup(server.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "reporting-fixture", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func call(t *testing.T, s *mcp.ClientSession, tool string, arguments any, wantError string) map[string]any {
	t.Helper()
	result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Content) != 1 {
		t.Fatalf("unexpected content: %+v", result.Content)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if wantError != "" {
		if !result.IsError || !strings.Contains(text, wantError) {
			t.Fatalf("wanted tool error containing %q, got %q", wantError, text)
		}
		return nil
	}
	var payload map[string]any
	if result.IsError {
		t.Fatal(text)
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func check(t *testing.T, payload map[string]any, key string, want any) {
	t.Helper()
	var actual any = payload
	for _, part := range strings.Split(key, ".") {
		object, ok := actual.(map[string]any)
		if !ok {
			t.Fatalf("%s: expected object at %s, got %v", key, part, actual)
		}
		actual, ok = object[part]
		if !ok {
			t.Fatalf("missing response field %s at %s", key, part)
		}
	}
	if !reflect.DeepEqual(actual, want) {
		t.Errorf("%s = %#v, want %#v", key, actual, want)
	}
}

func TestReportingOverStreamableHTTP(t *testing.T) {
	session := connectFixture(t, fixture{})
	daily := call(t, session, "get_daily_gain_loss", nil, "")
	check(t, daily, "accountCount", float64(2))
	check(t, daily, "asOfDate", time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly))
	check(t, daily, "totalValue.base.amount", float64(128))
	check(t, daily, "totalValue.local.currency", "CAD")
	check(t, daily, "totalDayGainLoss.base.amount", 3.25)
	check(t, daily, "totalDayGainLossPct", "1.2500")
	check(t, daily, "performance.returnMethod", "timeWeighted")
	cash := daily["accounts"].([]any)[0].(map[string]any)
	check(t, cash, "totalValue", float64(60))
	check(t, cash, "totalValueBase", float64(88))
	check(t, cash, "dayGainLossAmount", nil)
	check(t, cash, "dayGainLossBase.amount", 3.25)

	overview := call(t, session, "get_portfolio_overview", nil, "")
	check(t, overview, "scope", daily["scope"])
	check(t, overview, "asOfDate", "2026-01-02")
	check(t, overview, "totalMarketValue.base.amount", float64(145))
	check(t, overview, "totalDayChange.base.amount", float64(5))
	check(t, overview, "totalDayChangePct", "3.5714")
	check(t, overview, "dayChangeBasis", "holdings_quote_change")
	check(t, overview, "holdingsCount", float64(2))
	check(t, overview, "weekChange.gain.currency", "CAD")
	check(t, overview, "weekChange.gainPct", "1.2500")
	check(t, overview, "monthChange.returnMethod", "timeWeighted")
	check(t, overview, "monthChange.endDate", daily["asOfDate"])
	allocation := call(t, session, "get_asset_allocation", nil, "")
	check(t, allocation, "totalMarketValue.base.amount", float64(145))

	performance := call(t, session, "get_performance_summary", map[string]string{
		"startDate": "2025-12-01", "endDate": "2025-12-08",
	}, "")
	check(t, performance, "startDate", "2025-12-01")
	check(t, performance, "endDate", "2025-12-08")
	check(t, performance, "returnViews.moneyWeighted.annualized", "20.0000")
	check(t, performance, "returnViews.returnOnCost.period", nil)
	check(t, performance, "volatility", "0.0000")
	check(t, performance, "maxDrawdown", "-1.2500")
	refresh := call(t, session, "refresh_portfolio", nil, "")
	check(t, refresh, "status", "accepted")
	check(t, refresh, "completionStatus", "unconfirmed")
	check(t, refresh, "observation", "completionObserved")
	call(t, session, "get_performance_summary", map[string]string{"endDate": "2099-01-01"}, "last completed")
	call(t, session, "get_performance_summary", map[string]string{"startDate": "2025-13-01"}, "startDate")
}

func TestLegacyAndUnavailableReports(t *testing.T) {
	t.Run("legacy zero return and missing holdings change", func(t *testing.T) {
		session := connectFixture(t, fixture{legacy: true, periodAmount: "0", stockChange: "null", mixedDates: true})
		payload := call(t, session, "get_portfolio_overview", nil, "")
		check(t, payload, "asOfStatus", "mixedDates")
		check(t, payload, "asOfDate", nil)
		check(t, payload, "totalDayChange", nil)
		check(t, payload, "weekChange.gain.amount", float64(0))
		check(t, payload, "weekChange.gainPct", "0.0000")
		check(t, payload, "weekChange.returnMethod", "valueReturn")
	})
	t.Run("clipped period and money-weighted fallback", func(t *testing.T) {
		session := connectFixture(t, fixture{shortWindow: true, stockChange: `{"base":"5","local":null}`, rawReturns: `{
			"twr":{"period":null,"unavailableReason":"Unknown transfer"},
			"moneyWeighted":{"period":"0.02","annualized":null},"returnOnCost":{"period":null}}`})
		payload := call(t, session, "get_portfolio_overview", nil, "")
		check(t, payload, "totalDayChange", nil)
		check(t, payload, "weekChange.status", "partial")
		check(t, payload, "weekChange.returnMethod", "moneyWeighted")
		check(t, payload, "weekChange.gainPct", "2.0000")
	})
	t.Run("upstream no data", func(t *testing.T) {
		session := connectFixture(t, fixture{quality: "noData"})
		payload := call(t, session, "get_daily_gain_loss", nil, "")
		check(t, payload, "totalDayGainLoss", nil)
		check(t, payload, "performance.status", "unavailable")
		check(t, payload, "totalValue.base.amount", float64(128))
	})
	t.Run("empty scope", func(t *testing.T) {
		session := connectFixture(t, fixture{empty: true})
		payload := call(t, session, "get_daily_gain_loss", nil, "")
		check(t, payload, "asOfDate", nil)
		check(t, payload, "performance.status", "unavailable")
		check(t, payload, "totalValue.base.currency", "CAD")
		check(t, payload, "totalValue.base.amount", float64(0))
	})
}

func TestReportingErrors(t *testing.T) {
	noBasis := ""
	for _, tc := range []struct {
		name, tool, errorText string
		fixture               fixture
	}{
		{"missing cash FX", "get_portfolio_overview", "marketValue.base is missing", fixture{cashBase: "null"}},
		{"malformed amount", "get_portfolio_overview", "invalid number", fixture{cashBase: `"invalid"`}},
		{"non-finite amount", "get_portfolio_overview", "finite decimal", fixture{cashBase: "1e400"}},
		{"mixed scope holding", "get_portfolio_overview", "out-of-scope position", fixture{extraHolding: true}},
		{"null holdings", "get_portfolio_overview", "holdings response is null", fixture{nullHoldings: true}},
		{"archived status missing", "get_daily_gain_loss", "archived status", fixture{badAccount: true}},
		{"unknown FX", "get_daily_gain_loss", "invalid fxRateToBase", fixture{valuationFX: "null"}},
		{"zero FX", "get_daily_gain_loss", "invalid fxRateToBase", fixture{valuationFX: "0"}},
		{"partial valuation", "get_daily_gain_loss", "valuation is incomplete", fixture{valueStatus: "unavailable"}},
		{"different period", "get_daily_gain_loss", "instead of", fixture{shortWindow: true}},
		{"missing valuation date", "get_daily_gain_loss", "expected one account valuation", fixture{noValuation: true}},
		{"missing period", "get_performance_summary", "missing its effective period", fixture{rawPeriod: "{}"}},
		{"invalid period", "get_performance_summary", "invalid Wealthfolio performance period", fixture{rawPeriod: `{"startDate":"2099-01-01","endDate":"2099-01-02"}`}},
		{"unknown quality", "get_performance_summary", "unknown Wealthfolio performance quality", fixture{quality: "futureStatus"}},
		{"missing gain basis", "get_performance_summary", "missing its basis", fixture{gainBasis: &noBasis}},
		{"conflicting gain status", "get_performance_summary", "unavailable performance gain contains an amount", fixture{gainStatus: "unavailable"}},
		{"unknown gain status", "get_performance_summary", "unknown Wealthfolio performance amount status", fixture{gainStatus: "futureStatus"}},
		{"missing return schema", "get_performance_summary", "missing returns.twr", fixture{rawReturns: "{}"}},
		{"incomplete named return schema", "get_performance_summary", "missing named return views", fixture{rawReturns: `{"twr":{"period":0}}`}},
		{"invalid named TWR", "get_performance_summary", "decode performance TWR", fixture{rawReturns: `{"twr":{"period":"bad"},"moneyWeighted":{},"returnOnCost":{}}`}},
		{"invalid legacy TWR", "get_performance_summary", "decode performance TWR", fixture{rawReturns: `{"twr":"bad"}`}},
		{"overflow return ratio", "get_performance_summary", "percentage is outside", fixture{rawReturns: `{"twr":1e308}`}},
		{"wrong period currency", "get_performance_summary", "differs from Wealthfolio base currency", fixture{currency: "USD"}},
		{"missing complete gain", "get_performance_summary", "summary.amount is missing", fixture{periodAmount: "null"}},
		{"period upstream failure", "get_portfolio_overview", "get 7-day performance", fixture{periodCode: 503}},
		{"unexpected refresh response", "refresh_portfolio", "expected 202", fixture{refreshStatus: 200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call(t, connectFixture(t, tc.fixture), tc.tool, nil, tc.errorText)
		})
	}
}

func TestActivityScopeAndCashFlow(t *testing.T) {
	t.Run("inactive source excluded before holdings aggregate", func(t *testing.T) {
		payload := call(t, connectFixture(t, fixture{mixedScope: true}), "get_portfolio_overview", nil, "")
		check(t, payload, "accountCount", float64(1))
		check(t, payload, "totalMarketValue.base.amount", float64(100))
	})
	t.Run("small cash amount keeps decimal precision", func(t *testing.T) {
		payload := call(t, connectFixture(t, fixture{cashBase: "1e-5"}), "get_portfolio_overview", nil, "")
		check(t, payload, "totalMarketValue.base.amount", 55.00001)
	})
	t.Run("cash deposit changes value with zero investment gain", func(t *testing.T) {
		payload := call(t, connectFixture(t, fixture{depositOnly: true}), "get_daily_gain_loss", nil, "")
		check(t, payload, "totalValue.base.amount", float64(175))
		check(t, payload, "totalDayGainLoss.base.amount", float64(0))
		check(t, payload, "totalDayGainLossPct", "0.0000")
		check(t, payload, "performance.returnMethod", "timeWeighted")
	})
}

func TestEmptyTransactionAccountDailyCoverage(t *testing.T) {
	t.Run("verified unstarted account excluded from both totals and performance scope", func(t *testing.T) {
		payload := call(t, connectFixture(t, fixture{cryptoHistory: "empty"}), "get_daily_gain_loss", nil, "")
		check(t, payload, "eligibleAccountCount", float64(3))
		check(t, payload, "accountCount", float64(2))
		check(t, payload, "valuationCoverage", "partial")
		check(t, payload, "scope", "active_non_archived_investment_and_cash_accounts_with_stored_daily_valuations")
		check(t, payload, "performance.scope", payload["scope"])
		check(t, payload, "performance.accountCount", float64(2))
		check(t, payload, "totalValue.base.amount", float64(128))
		check(t, payload, "totalDayGainLoss.base.amount", 3.25)
		if len(payload["accounts"].([]any)) != 2 || len(payload["excludedAccounts"].([]any)) != 1 {
			t.Fatalf("incorrect valuation coverage")
		}
		excluded := payload["excludedAccounts"].([]any)[0].(map[string]any)
		check(t, excluded, "accountId", "crypto")
		check(t, excluded, "reason", "empty_transaction_account_without_period_valuations")
	})
	t.Run("all eligible accounts excluded does not fabricate a closing value", func(t *testing.T) {
		payload := call(t, connectFixture(t, fixture{cryptoHistory: "empty", onlyCrypto: true}), "get_daily_gain_loss", nil, "")
		check(t, payload, "eligibleAccountCount", float64(1))
		check(t, payload, "accountCount", float64(0))
		check(t, payload, "valuationCoverage", "unavailable")
		check(t, payload, "asOfDate", nil)
		check(t, payload, "totalValue", nil)
		check(t, payload, "totalDayGainLoss", nil)
		check(t, payload, "performance.status", "unavailable")
	})
	for _, tc := range []struct{ state, message string }{
		{"activities", "expected one account valuation"},
		{"holdings", "expected one account valuation"},
		{"opening", "expected one account valuation"},
		{"holdingsMode", "expected one account valuation"},
		{"duplicates", "expected one account valuation"},
		{"wrongDate", "expected one account valuation"},
		{"nullValuations", "expected one account valuation"},
		{"missingActivityCount", "verify empty account transaction history"},
		{"nullActivityRows", "verify empty account transaction history"},
	} {
		t.Run(tc.state+" does not pass emptiness proof", func(t *testing.T) {
			call(t, connectFixture(t, fixture{cryptoHistory: tc.state}), "get_daily_gain_loss", nil, tc.message)
		})
	}
}
