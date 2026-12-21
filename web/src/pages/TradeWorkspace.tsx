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
