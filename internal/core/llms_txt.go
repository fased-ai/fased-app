package core

import (
	"fmt"
	"net/http"
)

// llmsTxtAPI serves GET /llms.txt so local AI harnesses, editors, and user scripts
// can discover Fased's self-hosted Market Data API, WebSocket streams, and MCP server.
func (h *HTTPHandler) llmsTxtAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	body := fmt.Sprintf(`# Fased Local Market Data & Agent API (v%s)

> Self-hosted local-first market data recorder, cross-exchange orderflow aggregator, and MCP server.
> All recorded SQLite partitions, credentials, and trade plans stay on the owner's machine.

## Authentication
- Create a read-scoped token (prefix: fased_mcp_...) in Settings -> Cloud & API -> External MCP / API Keys.
- Pass: Authorization: Bearer fased_mcp_<token>
- Read-scoped tokens can query read-only market endpoints and read-only MCP tools/resources.
- Mutations, recorder configuration, and custody signing require an authenticated owner session.

## Unified Market Data REST API
- GET /api/v1/market/points?dataset=<candles|trades|orderbook|funding|oi|liquidations|composite|options_gex>&venue=hyperliquid&symbol=BTC&base=BTC&interval=15m&from=0&to=0&limit=200&format=<json|ndjson|csv>
- GET /api/v1/market/composite?base=BTC&windowSec=3600
  Cross-exchange USD-normalized CVD, OI-weighted funding, Open Interest, and liquidations across Binance Futures, Bybit Linear, OKX Swap, Hyperliquid, and Deribit Perp.
- GET /api/v1/market/options/gex?base=BTC&expiry=all
  Free public Deribit options Gamma Exposure (GEX), Call Wall, Put Wall, Gamma Flip, Max Pain, ATM IV, 25-delta Skew, 1D/7D implied move, and expiry term structure for BTC, ETH, and SOL.
- GET /api/v1/market/heatmap?venue=hyperliquid&symbol=BTC&from=0&to=0&limit=48
  Historical L2 resting liquidity heatmap slices from the opt-in local recorder (falls back gracefully to live L2 when recorder is off).
- GET /api/v1/market/tpo?venue=hyperliquid&symbol=BTC&interval=30m&limit=48
  30m Market Profile (TPO) returning POC, 70%% Value Area (VAH/VAL), Initial Balance (IBH/IBL), and single prints.
- GET /api/v1/market/liquidations?base=BTC&venue=&from=0&to=0&limit=100
- GET /api/v1/market/recorder/status
  Opt-in 24/7 local SQLite recorder runtime state, tracked symbols, partition count, row totals, and disk usage.

## Real-Time WebSocket Multiplexer
- WS  /api/v1/stream (Subprotocol: fased.stream.v1)
- Subscribe frame: {"op":"sub","topics":["candle:hyperliquid:BTC:15m","composite:BTC","liquidation:BTC","heatmap:hyperliquid:BTC"]}
- Supported market topics:
  - candle:<venue>:<symbol>:<interval>[:style]
  - orderbook:<venue>:<symbol>
  - trade:<venue>:<symbol>
  - footprint:<venue>:<symbol>:<interval>
  - composite:<base>
  - liquidation:<base>
  - heatmap:<venue>:<symbol>

## Model Context Protocol (MCP)
- Endpoint: POST /mcp or POST /api/v1/mcp (JSON-RPC 2.0, protocol %s)
- Market & Orderflow read tools:
  - get_market_points
  - get_cross_exchange_composite
  - get_options_gex
  - get_orderbook_heatmap
  - get_tpo_profile
  - get_recorder_status
  - get_market_candles, get_orderbook, get_footprint, get_macro_or_sec
- MCP resources:
  - fased://market/recorder
  - fased://market/composite
  - fased://market/options
  - fased://market/watchlists
  - fased://workspace/status
`, Version, mcpProtocolVersion)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}
