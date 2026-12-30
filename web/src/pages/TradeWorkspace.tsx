import { stopNotice } from "../trade-engine";
import { useMarketHealth, streamWarning } from "../data-plugins";
import {
  effectiveHyperliquidStreamVenue,
  pluginIdForMarketVenue,
  venueDisplayName,
} from "../market-data";
import type { TradeModel } from "./trade/useTradeWorkspace";
import { TradeToolbar } from "./trade/TradeToolbar";
import { TradeDialogs } from "./trade/TradeDialogs";
import "./TradeWorkspace.css";
import { useTradeWorkspace } from "./trade/useTradeWorkspace";
import { TradePanes } from "./trade/TradePanes";
import { TradeTelemetry } from "./trade/TradeTelemetry";
export function TradeWorkspace() {
  const model = useTradeWorkspace();
  const {
    tradeLayout,
    session,
    catalogs,
    tradeAccountData,
    chartTiles,
    tradeInstruments,
    terminalLayout,
    swapActions,
    controls,
    tradeSummary,
    handleToggleWatchlist,
    isActiveWatchlisted,
  } = model;
  const notices = stopNotice(session.trade);
  if (session.core.mode !== "ready") {
    return (
      <section
        className="wt wt-pane-shell trd-shell"
        aria-label={session.t("Trade")}
      >
        <div className="trd-disconnected-card">
          <h1>{session.t("Trade")}</h1>
          <button
            type="button"
            className="primary"
            onClick={() => session.openSettingsModal("security")}
          >
            {session.t("Connect")}
          </button>
        </div>
      </section>
    );
  }

  return (
    <section
      className="wt wt-pane-shell trd-shell"
      aria-label={session.t("Trade")}
    >
      <TradeToolbar
        chartTiles={chartTiles}
        terminalLayout={terminalLayout}
        controls={controls}
        tradeSummary={tradeSummary}
        session={session}
        tradeLayout={tradeLayout}
        tradeInstruments={tradeInstruments}
        handleToggleWatchlist={handleToggleWatchlist}
        isActiveWatchlisted={isActiveWatchlisted}
      />
      {notices.length > 0 && (
        <div className="trd-stop-warning" role="alert">
          {notices.map((text) => session.t(text)).join(" · ")}
        </div>
      )}
      <FeedWarning model={model} />
      <div className="trd-body">
        <TradePanes model={model} />{" "}
      </div>
      <TradeTelemetry model={model} />{" "}
      <TradeDialogs
        swapActions={swapActions}
        session={session}
        catalogs={catalogs}
        tradeAccountData={tradeAccountData}
      />
    </section>
  );
}

function FeedWarning({
  model: { session, chartTiles },
}: {
  model: TradeModel;
}) {
  const tile = chartTiles.activeTile;
  const venue = effectiveHyperliquidStreamVenue(
    tile?.venue ?? "",
    tile?.venue === "lighter" ? session.lighterNetwork : session.hlNetwork,
  );
  const id = pluginIdForMarketVenue(venue);
  const health = useMarketHealth(
    session.core,
    id === "hyperliquid" || id === "lighter",
  );
  if (!tile) return null;
  const warning = streamWarning(health?.[id], venue, tile.symbol);
  if (!warning) return null;
  const [status, age] = warning.split(" · ");
  return (
    <div role="status" className="trd-feed-warning">
      <button
        type="button"
        onClick={() => session.navigate("data/exchanges?venue=" + id)}
      >
        {[
          tile.symbol,
          venueDisplayName(id),
          venue.endsWith("_testnet") && "Testnet",
          session.t(status),
          age,
        ]
          .filter(Boolean)
          .join(" · ")}
        {" · "}
        <u>{session.t("Check feed")}</u>
      </button>
    </div>
  );
}
