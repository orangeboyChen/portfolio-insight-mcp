# Portfolio Insight MCP

A [Model Context Protocol (MCP)](https://modelcontextprotocol.io/) server that bridges [Wealthfolio](https://wealthfolio.app/) portfolio data to AI agents. Enables AI platforms like [LobeHub](https://lobehub.com/) or Claude Desktop to query daily/weekly P&L and per-holding details, then perform analysis and push reports to Telegram.

## Use Case

A typical workflow: LobeHub's scheduled agent calls this MCP server every morning to fetch portfolio data from Wealthfolio, analyzes market movements with AI, and sends a daily investment report to Telegram.

```mermaid
graph LR
    A[Wealthfolio<br/>Portfolio Manager] -->|REST API| B[Portfolio Insight MCP<br/>Data Bridge]
    B -->|MCP Protocol| C[LobeHub / Claude Desktop<br/>AI Agent Platform]
    C -->|Analysis + News Search| D[AI Model<br/>GPT / Claude]
    D -->|Push Notification| E[Telegram Bot<br/>Daily Report]
```

### Call Flow

```
┌─────────────┐      ┌──────────────────────┐      ┌───────────────────┐
│ Wealthfolio │ ───► │ Portfolio Insight MCP │ ───► │ AI Agent (LobeHub)│
│ (Data Source)│ REST │ (MCP Server)         │ MCP  │                   │
└─────────────┘      └──────────────────────┘      └────────┬──────────┘
                                                             │
                                                    ┌────────▼──────────┐
                                                    │ Analyze holdings   │
                                                    │ Search market news │
                                                    │ Generate report    │
                                                    └────────┬──────────┘
                                                             │
                                                    ┌────────▼──────────┐
                                                    │ Telegram Bot       │
                                                    │ Push daily report  │
                                                    └───────────────────┘
```

**Workflow:**

1. **Data Fetching** — Portfolio Insight MCP pulls holdings, P&L from Wealthfolio's REST API
2. **MCP Exposure** — Data is exposed as standardized MCP Tools that any AI agent can call
3. **AI Analysis** — The AI agent invokes MCP Tools, combines data with internet news for comprehensive analysis
4. **Scheduled Push** — Via scheduled workflows (e.g., LobeHub cron), generates and pushes daily investment reports to Telegram

## Architecture

The project follows **Domain-Driven Design (DDD)** with a clean layered structure:

```
.
├── main.go                          # Entry point
├── internal/
│   ├── domain/portfolio/            # Domain layer: entities & repository port
│   ├── application/                 # Application layer: use-case orchestration
│   └── infrastructure/
│       ├── config/                  # Configuration loader
│       ├── wealthfolio/             # Infrastructure: Wealthfolio REST client
│       └── mcp/                     # Interface: MCP server (tool registration)
├── Dockerfile                       # Multi-stage distroless container
└── .github/workflows/               # CI/CD pipelines
```

| Layer | Responsibility |
|-------|---------------|
| **Domain** | Core business entities (`Holding`, `Account`, `HoldingDetail`) and repository interface |
| **Application** | Orchestrates use cases: daily P&L, weekly P&L, holdings detail |
| **Infrastructure** | External integrations (Wealthfolio HTTP client, config, MCP server) |

## MCP Tools

| Tool | Description |
|------|-------------|
| `refresh_portfolio` | Request a refresh and wait for the Wealthfolio SSE lifecycle |
| `get_daily_gain_loss` | Last completed calendar day’s performance and stored close valuations |
| `get_portfolio_overview` | Latest holdings market value, cost basis, unrealized gain and quote change, plus dated 7- and 30-day performance |
| `get_performance_summary` | Performance over an explicit date range, including gain, return method, risk and data quality |
| `get_asset_allocation` | Allocation by asset class with market value, gain/loss, weight |
| `get_holdings_detail` | Full per-holding details across all accounts (with 7-day/30-day price change %) |
| `get_recent_activities` | Recent transactions (buy/sell/dividend/deposit/withdrawal) sorted by date desc, with optional `limit` param |

### Response Fields

**Holdings Detail** includes: `accountName`, `symbol`, `name`, `assetClass`, `currency`, `quantity`, `price`, `marketValue`, `costBasis`, `dayChange`, `dayChangePct`, `weekChangePct`, `monthChangePct`, `totalGain`, `totalGainPct`, `weight`, `asOfDate`.

**Activity** includes: `id`, `accountName`, `date`, `activityType`, `symbol`, `symbolName`, `quantity`, `unitPrice`, `amount`, `fee`, `currency`.

### Valuation and performance contract

These three reports use the same account selection. Accounts must be active and non-archived and of type `SECURITIES`, `CRYPTOCURRENCY`, or `CASH`. The responses include the scope, account count, base currency and Wealthfolio valuation timezone. Holdings are requested per account so accounts are filtered before positions can be merged. Genuine cash and negative cash balances are included. The server uses Wealthfolio’s base amounts and never converts missing FX at parity. A `local` aggregate uses base currency whenever native currencies differ.

- **Daily.** `totalValue` sums Wealthfolio’s stored account valuations on `asOfDate`. The default date is the last completed calendar day in Wealthfolio’s configured timezone, including weekends and holidays. Performance covers the previous close through that day’s close. `totalDayGainLoss` and `totalDayGainLossPct` come from the explicit portfolio performance scope. Account gains in base currency are reported as `dayGainLossBase`. `dayGainLossAmount` is populated when the account and reporting currencies match. Use `totalValueBase` for each account’s recorded base value. The close-date FX rate describes the valuation, and converting a period gain at that rate can lose FX effects. The legacy `dayReturnPercentModDietz` field is null because these releases do not expose that measure. `valuationCoverage` reports whether all eligible accounts have stored closing valuations. An explicitly empty transaction-tracked account with no activities, live holdings, or valuation on either daily period boundary may be listed in `excludedAccounts`. In that case `accountCount` and all dated totals and performance metrics describe only the covered subset; `eligibleAccountCount` is the original account scope, and `valuationCoverage` is `partial`. If all eligible accounts are excluded, the closing value is null and coverage is `unavailable`. Other missing, duplicate, invalid, or incomplete account valuations remain errors.
- **Overview.** `totalMarketValue` sums current holdings market values as returned by Wealthfolio, including cash. `totalDayChange` is the sum of holdings quote changes. Its percent divides the sum by the sum of the holdings’ previous-close values when available and positive. The holdings values and their quote changes have different timing and calculation methods from the daily account valuation and performance, respectively. A single holding reference date gives `asOfStatus: "dateOnly"`. Mixed or missing dates give a null `asOfDate` with the corresponding status. A reference date alone cannot establish quote freshness.
- **Dated returns.** Overview week and month request 7 and 30 calendar days ending on the last completed day. Performance summary defaults to one calendar year ending on the last completed day. Explicit dates must precede or equal that cutoff, with the start before the end. The requested start is the opening valuation boundary and the end is the closing boundary. The response also reports Wealthfolio’s effective boundaries, which may be shorter if history is missing. Gains use the reported scope currency and gain basis. Return ratios are formatted in percent units, so upstream `0.0125` appears as `"1.2500"`. The displayed return selects available time-weighted return, then money-weighted return (period IRR), then the version’s value-based measure. Any annualized headline uses the same method. The summary exposes separate `returnViews` and upstream quality.
- **Availability.** Missing required valuation amounts, invalid numeric data, incompatible currencies, or failed requests yield tool errors. Upstream optional metrics can be null with availability or warnings. A supplied zero remains zero. The daily tool rejects a performance window with mismatched effective dates when it contains a gain or return. Treat partial-quality results accordingly.
- **Refresh.** `status: "accepted"` confirms Wealthfolio accepted the request with HTTP 202. The MCP opens the SSE stream before the POST and waits up to 90 seconds for market start, market result, portfolio start, and portfolio completion. The response reports `observation` as `completionObserved`, `failureObserved`, `timedOut`, `streamInterrupted`, or `invalidEvent`. An observed failure includes upstream asset sync failures or portfolio errors even if a completion event follows. The MCP allows one refresh observation per server process. The shared stream carries no request ID, so `completionStatus` is always `unconfirmed`. After an observed completion, check the daily tool’s exact closing date, effective performance window and quality, plus the overview’s valuation reference date. Reliable request-level completion would require a job ID in the POST response and matching lifecycle events from Wealthfolio.

For example, a portfolio with a CAD 128 closing account valuation and CAD 3.25 period gain can also have CAD 145 in the latest holdings view and CAD 5 of holdings quote change. A cash-only contribution of CAD 75 can raise a closing account valuation from CAD 100 to CAD 175 with CAD 0 period gain and a 0% return.

The source contracts checked were Wealthfolio [3.8.0](https://github.com/wealthfolio/wealthfolio/tree/8f6f9898d30e84d7215e01d3d06cd65e02c9ab1b), [3.13.1](https://github.com/wealthfolio/wealthfolio/tree/e9410048b7291e4c308cf2cceeb66e6570a90f75), and [3.14.1](https://github.com/wealthfolio/wealthfolio/tree/60ce4477a90067bbe70ace3e4b3af031a171a3b8). These correspond to public tags of the [patched container](https://github.com/orangeboyChen/wealthfolio/pkgs/container/wealthfolio). The fork’s build uses upstream release sources with Connect and database compatibility patches. The integration reads the older direct return ratios and the 3.14 named return views. Selected API annotations appear in the upstream OpenAPI document. The route handlers and serialized core types define the reporting payloads used here.

## Wealthfolio API Endpoints Used

This server consumes the following Wealthfolio REST API endpoints:

| Method | Endpoint | Purpose |
|--------|----------|---------|
| GET | `/api/v1/auth/status` | Check if authentication is required |
| POST | `/api/v1/auth/login` | Login and obtain session token |
| GET | `/api/v1/accounts?includeArchived=false` | List active accounts |
| POST | `/api/v1/holdings/query` | Query holdings (all or by account) |
| GET | `/api/v1/settings` | Read base currency and valuation timezone |
| GET | `/api/v1/valuations/history` | Read the stored account valuation for a specific calendar date |
| POST | `/api/v1/performance/summary` | Measure performance for a date range and explicit account scope |
| GET | `/api/v1/market-data/quotes/history?symbol=` | Get historical price quotes |
| POST | `/api/v1/portfolio/update` | Trigger portfolio refresh (async) |
| POST | `/api/v1/activities/search` | Search activities with pagination & filters |

## Agent Prompt

An English-language agent prompt file is available at [`PROMPT.md`](./PROMPT.md). It provides AI agents with complete instructions on how to use the MCP tools, the recommended workflow, message format examples, and guidelines for portfolio analysis and Telegram reporting.

## Prerequisites

- A running [Wealthfolio](https://wealthfolio.app/) instance (self-hosted or cloud)
- Go 1.23+ (for local development)
- Docker (optional, for containerized deployment)

## Configuration

Copy `.env.example` to `.env` and fill in values:

```bash
cp .env.example .env
```

| Variable | Required | Description |
|----------|----------|-------------|
| `WEALTHFOLIO_BASE_URL` | Yes | Base URL of your Wealthfolio instance |
| `WEALTHFOLIO_PASSWORD` | No | Password if Wealthfolio auth is enabled |
| `MCP_TRANSPORT` | No | `stdio` or `http` (default `http`) |
| `MCP_ADDR` | No | Listen address for HTTP mode (default `:8080`) |
| `MCP_AUTH_TOKEN` | No | Bearer token for HTTP mode authentication |
| `LOG_LEVEL` | No | `debug`, `info`, `warn`, `error` |

## Running Locally

```bash
# Install dependencies
go mod download

# Run in HTTP mode (default, Streamable HTTP transport)
go run .

# Run in stdio mode (for MCP client integration, e.g., Claude Desktop)
MCP_TRANSPORT=stdio go run .
```

## Docker

```bash
# Build
docker build -t portfolio-insight-mcp .

# Run (HTTP mode)
docker run --rm --env-file .env -p 8080:8080 portfolio-insight-mcp
```

## Deployment

### Option 1: HTTP Mode (Docker)

Pre-built multi-arch images (`linux/amd64`, `linux/arm64`) are published to GHCR on every tagged release:

```bash
docker pull ghcr.io/orangeboychen/portfolio-insight-mcp:<version>

# Run as HTTP server
docker run --rm --env-file .env -p 8080:8080 ghcr.io/orangeboychen/portfolio-insight-mcp:latest
```

Then configure your MCP client to connect via Streamable HTTP:

```json
{
  "mcpServers": {
    "portfolio-insight": {
      "url": "http://<host>:8080/mcp",
      "headers": {
        "Authorization": "Bearer <your_MCP_AUTH_TOKEN>"
      }
    }
  }
}
```

### Option 2: stdio Mode (Local Binary)

Download the binary from [GitHub Releases](https://github.com/orangeboyChen/portfolio-insight-mcp/releases) or build from source:

```bash
go install github.com/orangeboyChen/portfolio-insight-mcp@latest
```

Then configure your MCP client (e.g., Claude Desktop, LobeHub) to invoke the binary directly:

```json
{
  "mcpServers": {
    "portfolio-insight": {
      "command": "/path/to/portfolio-insight-mcp",
      "env": {
        "WEALTHFOLIO_BASE_URL": "http://your-wealthfolio:3000",
        "WEALTHFOLIO_PASSWORD": "your-password",
        "MCP_TRANSPORT": "stdio"
      }
    }
  }
}
```

## CI/CD

- **CI** (`ci.yml`): Runs lint + tests on every push/PR to `master`
- **Release** (`release.yml`): On `v*.*.*` tags — lint, test, build & push multi-arch Docker image to GHCR, create GitHub Release

## License

MIT
