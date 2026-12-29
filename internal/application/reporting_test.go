package application

import (
	"context"
	"testing"
	"time"

	"github.com/orangeboyChen/portfolio-insight-mcp/internal/domain/portfolio"
)

type calendarRepo struct {
	portfolio.Repository
	timezone *string
	currency string
}

func (r calendarRepo) GetSettings(context.Context) (portfolio.Settings, error) {
	return portfolio.Settings{BaseCurrency: r.currency, Timezone: r.timezone}, nil
}

func (r calendarRepo) GetAccounts(context.Context) ([]portfolio.Account, error) {
	return nil, nil
}

func TestReportingCalendar(t *testing.T) {
	for _, tc := range []struct {
		name string
		zone *string
		want dateRange
	}{
		{"UTC after midnight", strPtr("UTC"), dateRange{Start: "2026-03-07", End: "2026-03-08"}},
		{"New York before midnight on DST change", strPtr("America/New_York"), dateRange{Start: "2026-03-06", End: "2026-03-07"}},
		{"blank setting uses upstream UTC default", strPtr(""), dateRange{Start: "2026-03-07", End: "2026-03-08"}},
		{"missing timezone", nil, dateRange{}},
		{"bad timezone", strPtr("Mars/Olympus"), dateRange{}},
		{"machine timezone is not allowed", strPtr("Local"), dateRange{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := NewPortfolioService(calendarRepo{timezone: tc.zone, currency: "CAD"})
			service.now = func() time.Time { return time.Date(2026, time.March, 9, 1, 30, 0, 0, time.UTC) }
			scope, err := service.reportingContext(t.Context())
			if tc.want == (dateRange{}) {
				if err == nil {
					t.Fatal("expected invalid timezone to fail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := scope.previousDays(1); got != tc.want {
				t.Fatalf("window = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func strPtr(value string) *string { return &value }
