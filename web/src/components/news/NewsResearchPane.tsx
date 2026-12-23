import { useEffect, useState } from "react";

import { cleanDisplayTicker, formatPriceSmart } from "../../unified-markets";
import { CandlestickChart, Play, Zap } from "../../icons";

import {
  formatCompactUSD,
  formatSignedPct,
  venueDisplayName,
} from "../../news";

import { type NewsPaneKind } from "./news-desk-templates";

import { AssetBadge } from "./NewsVisualAtoms";

import type { useNewsMarkets } from "./useNewsMarkets";

import type { NewsCommandTerminalProps } from "./NewsCommandTerminal";
import { fetchSeasonality, type SeasonalitySnapshot } from "../../market-data";
import { observeVisiblePane } from "../../stream-store";

import type { NewsPaneView } from "./useNewsDesk";

function SeasonalGrid({
  core,
  symbol,
  refresh,
}: Pick<NewsCommandTerminalProps, "core"> & {
  symbol: string;
  refresh: number;
}) {
  const [seasonality, setSeasonality] = useState<SeasonalitySnapshot | null>(
    null,
  );
  useEffect(() => {
    if (core.mode !== "ready") return;
    return observeVisiblePane(() => {
      const ctrl = new AbortController();
      setSeasonality(null);
      void fetchSeasonality(core, "hyperliquid", symbol, ctrl.signal)
        .then((data) => {
          if (!ctrl.signal.aborted) setSeasonality(data);
        })
        .catch(() => {});
      return () => ctrl.abort();
    });
  }, [core, symbol, refresh]);
  return (
    <div className="nws-cmd-seas-grid f-mono">
      {(seasonality?.monthly ?? []).map((m) => (
        <div
          key={m.month}
          className={`nws-cmd-seas-cell ${m.avgRetPct >= 0 ? "is-bull" : "is-bear"}`}
        >
          <span>{m.label}</span>
          <strong>{formatSignedPct(m.avgRetPct)}</strong>
        </div>
      ))}
    </div>
  );
}
export function ResearchPane({
  kind,
  t,
  core,
  onNavigateTasks,
  onOpenTickerChart,
  markets,
  view,
}: Pick<
  NewsCommandTerminalProps,
  "core" | "t" | "onNavigateTasks" | "onOpenTickerChart"
> & {
  kind: NewsPaneKind;
  markets: ReturnType<typeof useNewsMarkets>;
  view: NewsPaneView;
}) {
  const { screenerTab, seasonSymbol, set } = view;
  const {
    marketRefreshNonce,
    screener,
    perpsMatrix,
    defiIntel,
    newsTasks,
    runningTaskId,
    handleRunTask,
    handleTradeAsset,
  } = markets;
  const grid = (
    <SeasonalGrid
      key={seasonSymbol}
      core={core}
      symbol={seasonSymbol}
      refresh={marketRefreshNonce}
    />
  );
  if (kind === "screener")
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid="terminal-panel-screener"
      >
        {screenerTab === "screener" ? (
          <div className="nws-cmd-wl-list">
            {(perpsMatrix?.rows?.length
              ? perpsMatrix.rows.slice(0, 8).map((r) => ({
                  key: `${r.venue}-${r.symbol}`,
                  symbol: r.symbol,
                  venue: r.venue,
                  price: r.markPrice,
                  chg: r.change24hPct,
                  meta: `${r.fundingAprPct >= 0 ? "+" : ""}${r.fundingAprPct.toFixed(0)}% APR`,
                }))
              : (screener?.assets ?? []).slice(0, 8).map((a) => ({
                  key: a.symbol,
                  symbol: a.chartSymbol || a.symbol,
                  venue: a.venue || "hyperliquid",
                  price: a.price,
                  chg: a.change24hPct,
                  meta: a.sector,
                }))
            ).map((row) => {
              const cleanSym = cleanDisplayTicker(row.symbol);
              const barPct = Number.isFinite(row.chg)
                ? Math.min(100, Math.round(Math.abs(row.chg) * 9))
                : 0;
              return (
                <div key={row.key} className="nws-cmd-wl-row">
                  <button
                    type="button"
                    className="nws-cmd-wl-sym"
                    title={`${cleanSym} · ${venueDisplayName(row.venue)}`}
                    onClick={() =>
                      onOpenTickerChart(row.symbol, undefined, row.venue)
                    }
                  >
                    <AssetBadge
                      symbol={row.symbol}
                      venue={row.venue}
                      label={cleanSym}
                      size="sm"
                    />
                    <strong>{cleanSym}</strong>
                    <span className="f-mono nws-pill-count">{row.meta}</span>
                  </button>
                  <span className="f-mono nws-cmd-wl-px">
                    {formatPriceSmart(row.price)}
                  </span>
                  <span
                    className={`f-mono nws-cmd-wl-chg ${row.chg >= 0 ? "is-bull" : "is-bear"}`}
                  >
                    {barPct > 0 && (
                      <span
                        className="nws-chg-fill"
                        style={{ width: `${barPct}%` }}
                        aria-hidden="true"
                      />
                    )}
                    <span className="nws-chg-val">
                      {formatSignedPct(row.chg)}
                    </span>
                  </span>
                  <button
                    type="button"
                    className="f-icon-btn nws-row-trade-ico"
                    title={`${t("Trade")} ${cleanSym}`}
                    aria-label={`${t("Trade")} ${cleanSym}`}
                    onClick={() =>
                      handleTradeAsset(
                        row.symbol,
                        row.venue,
                        undefined,
                        cleanSym,
                        undefined,
                        undefined,
                        row.price,
                        row.chg,
                      )
                    }
                  >
                    <CandlestickChart size={12} aria-hidden="true" />
                  </button>
                </div>
              );
            })}
          </div>
        ) : (
          grid
        )}
      </article>
    );
  if (kind === "seasonality")
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid="terminal-panel-seasonality"
      >
        <div className="nws-cmd-card-head">
          <div className="nws-cmd-pills-inline">
            {(["BTC", "ETH", "SOL"] as const).map((sym) => (
              <button
                key={sym}
                type="button"
                className={`nws-cat-pill f-mono ${seasonSymbol === sym ? "is-active" : ""}`}
                onClick={() => set("seasonSymbol")(sym)}
              >
                {sym}
              </button>
            ))}
          </div>
        </div>
        {grid}
      </article>
    );
  if (kind === "defi")
    return (
      <article
        className="f-panel nws-cmd-card"
        data-testid="terminal-panel-defi"
      >
        {defiIntel && defiIntel.totalTvlUsd > 0 && (
          <div className="nws-cmd-card-head is-compact-end">
            <span className="f-mono nws-pill-count">
              {`TVL ${formatCompactUSD(defiIntel.totalTvlUsd)}`}
            </span>
          </div>
        )}
        <div className="nws-cmd-wl-list">
          {(defiIntel?.protocols ?? []).slice(0, 8).map((p) => (
            <div key={p.name} className="nws-cmd-wl-row">
              <span className="nws-cmd-wl-sym">
                <strong>{p.name}</strong>
                {p.chain && (
                  <span className="f-mono nws-pill-count">{p.chain}</span>
                )}
              </span>
              <span className="f-mono nws-cmd-wl-px">
                {formatCompactUSD(p.tvlUsd)}
              </span>
              <span
                className={`f-mono nws-cmd-wl-chg ${p.change1dPct >= 0 ? "is-bull" : "is-bear"}`}
              >
                {formatSignedPct(p.change1dPct)}
              </span>
              <span className="f-mono nws-pill-count">
                {p.category || "DeFi"}
              </span>
            </div>
          ))}
          {(!defiIntel || defiIntel.protocols.length === 0) && (
            <p className="nws-empty-inline">{t("No market data yet")}</p>
          )}
        </div>
      </article>
    );

  return (
    <article
      className="f-panel nws-cmd-card"
      data-testid="terminal-panel-workflows"
    >
      <div className="nws-cmd-card-head is-compact-end">
        <button
          type="button"
          className="wt-btn-soft nws-cmd-mini-btn"
          onClick={onNavigateTasks}
        >
          {t("View Tasks")}
        </button>
      </div>
      <div className="nws-cmd-wf-list">
        {newsTasks.length === 0 ? (
          <div className="nws-cmd-wf-empty">
            <p className="nws-empty-inline">{t("No news workflows yet")}</p>
            <button
              type="button"
              className="wt-btn-soft"
              onClick={onNavigateTasks}
            >
              <Zap size={12} aria-hidden="true" />
              <span>{t("Create Workflow")}</span>
            </button>
          </div>
        ) : (
          newsTasks.map((tk) => (
            <div key={tk.id} className="nws-cmd-wf-row">
              <div className="nws-cmd-cal-info">
                <strong>{tk.name}</strong>
                <span className="f-mono nws-pill-count">
                  {`${tk.status} · ${tk.scheduleSpec?.eventFilter || tk.scheduleKind}`}
                </span>
              </div>
              <button
                type="button"
                className="wt-btn-soft nws-cmd-mini-btn"
                disabled={runningTaskId === tk.id}
                onClick={() => void handleRunTask(tk.id)}
              >
                <Play size={10} aria-hidden="true" />
                <span>{t("Run Now")}</span>
              </button>
            </div>
          ))
        )}
      </div>
    </article>
  );
}
