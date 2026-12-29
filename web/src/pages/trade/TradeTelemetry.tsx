import { tradeExecutionLabel } from "../../trade-engine";
import { venueDisplayName } from "../../market-data";
import { useEffect, useState } from "react";
import { WorkspaceTelemetry } from "../../components/WorkspaceTelemetry";
import { cleanDisplayTicker } from "../../unified-markets";
import { StatusDotRail } from "../../components/StatusDotRail";
import type { TradeModel } from "./useTradeWorkspace";
export function TradeTelemetry({ model }: { model: TradeModel }) {
  const { session, chartTiles, tradeInstruments, tradeSummary } = model;
  const account = session.accounts.find(
    (a) => a.id === session.selectedAccountId,
  );
  const mode = tradeExecutionLabel(
    session.selectedAccountId,
    session.selectedVenueAccount?.network ?? account?.cluster,
  );
  return (
    <WorkspaceTelemetry
      left={
        <>
          <StatusDotRail
            items={[
              {
                id: "trading",
                label: session.t("Trading"),
                tone: tradeInstruments.killActive
                  ? "danger"
                  : mode === "Live execution"
                    ? "ok"
                    : "muted",
                tooltip: `${session.t("Trading")} · ${
                  tradeInstruments.killActive
                    ? session.t("Kill switch")
                    : session.t(mode)
                }`,
                alertText: tradeInstruments.killActive
                  ? session.t("Kill switch")
                  : undefined,
                onClick: () => session.navigate("wallets/api"),
              },
            ]}
          />
          {chartTiles.activeTile && (
            <span className="wt-tbar-item f-mono">
              <b>
                {chartTiles.activeTile.venue.trim().toLowerCase() ===
                  "solana" && tradeInstruments.activeSolanaMeta?.symbol
                  ? tradeInstruments.activeSolanaMeta.symbol
                  : cleanDisplayTicker(
                      chartTiles.activeTile.symbol,
                      chartTiles.activeTile.label,
                    )}
              </b>
              <span>{venueDisplayName(chartTiles.activeTile.venue)}</span>
            </span>
          )}
          <span className="wt-tbar-item f-mono">
            {session.t("Positions")} <b>{tradeSummary.openPositionsTotal}</b>
          </span>
          <span className="wt-tbar-item f-mono">
            {session.t("Orders")} <b>{tradeSummary.openOrdersTotal}</b>
          </span>
          <span className="wt-tbar-item f-mono">
            {session.t("Running strategies")}{" "}
            <b>{tradeSummary.activeBotsCount}</b>
          </span>
        </>
      }
      right={
        <>
          <span className="wt-tbar-item f-mono">
            {session.t(tradeSummary.equityLabel)}{" "}
            <b>{tradeSummary.equityDisplay}</b>
          </span>
          {session.enabledExchanges !== null && (
            <button
              type="button"
              className="wt-tbar-btn f-mono"
              onClick={() => session.navigate("data/exchanges")}
            >
              {session.t("Feeds")} <b>{session.enabledExchanges.length}</b>
            </button>
          )}
          <LiveTerminalClock />
        </>
      }
    />
  );
}
function LiveTerminalClock() {
  const [now, setNow] = useState<Date>(() => new Date());
  useEffect(() => {
    const id = window.setInterval(() => setNow(new Date()), 1000);
    return () => window.clearInterval(id);
  }, []);
  const pad = (n: number) => String(n).padStart(2, "0");
  const localStr = `${pad(now.getHours())}:${pad(now.getMinutes())}:${pad(now.getSeconds())}`;
  const utcStr = `${pad(now.getUTCHours())}:${pad(now.getUTCMinutes())}:${pad(now.getUTCSeconds())} UTC`;
  return (
    <span
      className="wt-tbar-item f-mono trd-live-clock"
      data-testid="trade-live-clock"
      title={utcStr}
    >
      {localStr}
    </span>
  );
}
