import { useEffect, useMemo, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Shield } from "../../icons";
import {
  fetchBTCOnchainStats,
  fetchCFTCCOT,
  fetchCohorts,
  fetchDeFiLlamaIntel,
  fetchEconomicCalendar,
  fetchEstimatedLiqMap,
  fetchHyperliquidIntel,
  fetchMacroSeries,
  fetchPerpsMatrix,
  fetchScreenerHeatmap,
  fetchSeasonality,
  fetchSECFilings,
  fetchSpotETFFlows,
  fetchTreasuryYieldCurve,
  formatCompactVolume,
  formatMarketPrice,
  type BTCOnchainStatsSnapshot,
  type CFTCCOTSnapshot,
  type CohortSnapshot,
  type DeFiLlamaIntelSnapshot,
  type EconomicCalendarEvent,
  type EconomicCalendarSnapshot,
  type EstimatedLiqMapSnapshot,
  type HyperliquidIntelSnapshot,
  type MacroPoint,
  type PerpsMatrixRow,
  type PerpsMatrixSnapshot,
  type ScreenerHeatmapSnapshot,
  type SECFiling,
  type SeasonalitySnapshot,
  type SpotETFFlowsSnapshot,
  type TreasuryYieldCurveSnapshot,
} from "../../market-data";
import { MacroIntelTabView } from "./OrderflowAnalyticsTabs";
import "./MarketIntelPanel.css";

export type IntelSubTab =
  | "perps"
  | "hl"
  | "defi"
  | "calendar"
  | "screener"
  | "liqmap"
  | "seasonality"
  | "macro";

type PerpsSortKey = "volume" | "oi" | "funding" | "change";

function formatShortTimeUTC(unixSec: number): string {
  const d = new Date(unixSec * 1000);
  const mon = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");
  const hh = String(d.getUTCHours()).padStart(2, "0");
  const mm = String(d.getUTCMinutes()).padStart(2, "0");
  return `${mon}-${day} ${hh}:${mm}`;
}

export function MarketIntelPanel({
  venue,
  symbol,
  reloadNonce = 0,
  allowedTabs,
  defaultSubTab,
  layout = "dock",
  cohorts: cohortsProp,
  macro: macroProp,
  seriesId: seriesIdProp,
  onSelectSeries: onSelectSeriesProp,
  cikDraft: cikDraftProp,
  onCikDraftChange: onCikDraftChangeProp,
  onCommitCIK: onCommitCIKProp,
  secFilings: secFilingsProp,
  onSelectSymbol,
  onCreateMacroTaskGate,
}: {
  venue: string;
  symbol: string;
  reloadNonce?: number;
  allowedTabs?: IntelSubTab[];
  defaultSubTab?: IntelSubTab;
  layout?: "dock" | "full";
  cohorts?: CohortSnapshot | null;
  macro?: MacroPoint[];
  seriesId?: string;
  onSelectSeries?: (sid: string) => void;
  cikDraft?: string;
  onCikDraftChange?: (next: string) => void;
  onCommitCIK?: () => void;
  secFilings?: SECFiling[];
  onSelectSymbol?: (venue: string, symbol: string) => void;
  onCreateMacroTaskGate?: (ev: EconomicCalendarEvent) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const initialTab: IntelSubTab =
    defaultSubTab && (!allowedTabs || allowedTabs.includes(defaultSubTab))
      ? defaultSubTab
      : allowedTabs && allowedTabs.length > 0
        ? allowedTabs[0]
        : "perps";
  const [subTab, setSubTab] = useState<IntelSubTab>(initialTab);
  const [perpsSort, setPerpsSort] = useState<PerpsSortKey>("volume");

  const [localCohorts, setLocalCohorts] = useState<CohortSnapshot | null>(null);
  const [localMacro, setLocalMacro] = useState<MacroPoint[]>([]);
  const [localSeriesId, setLocalSeriesId] = useState("CPIAUCSL");
  const [localCikDraft, setLocalCikDraft] = useState("0000320193");
  const [localCik, setLocalCik] = useState("");
  const [localSecFilings, setLocalSecFilings] = useState<SECFiling[]>([]);
  const [cotSnap, setCotSnap] = useState<CFTCCOTSnapshot | null>(null);
  const [treasurySnap, setTreasurySnap] =
    useState<TreasuryYieldCurveSnapshot | null>(null);
  const [etfSnap, setEtfSnap] = useState<SpotETFFlowsSnapshot | null>(null);
  const [btcOnchain, setBtcOnchain] = useState<BTCOnchainStatsSnapshot | null>(
    null,
  );

  const cohorts = cohortsProp !== undefined ? cohortsProp : localCohorts;
  const macro = macroProp !== undefined ? macroProp : localMacro;
  const seriesId = seriesIdProp ?? localSeriesId;
  const onSelectSeries = onSelectSeriesProp ?? setLocalSeriesId;
  const cikDraft = cikDraftProp ?? localCikDraft;
  const onCikDraftChange = onCikDraftChangeProp ?? setLocalCikDraft;
  const onCommitCIK =
    onCommitCIKProp ??
    (() => {
      const clean = localCikDraft.trim();
      if (/^\d{1,10}$/.test(clean)) setLocalCik(clean);
    });
  const secFilings = secFilingsProp ?? localSecFilings;
  const isFull = layout === "full";

  useEffect(() => {
    if (
      allowedTabs &&
      allowedTabs.length > 0 &&
      !allowedTabs.includes(subTab)
    ) {
      setSubTab(allowedTabs[0]);
    }
  }, [allowedTabs, subTab]);

  useEffect(() => {
    if (core.mode !== "ready" || subTab !== "macro") {
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    const tasks: Promise<unknown>[] = [
      fetchTreasuryYieldCurve(core, 30, controller.signal),
      fetchSpotETFFlows(core, controller.signal),
      fetchCFTCCOT(core, controller.signal),
      fetchBTCOnchainStats(core, controller.signal),
    ];
    if (macroProp === undefined) {
      tasks.push(
        fetchCohorts(core, "week", controller.signal),
        fetchMacroSeries(core, seriesId, 12, controller.signal),
        localCik
          ? fetchSECFilings(core, localCik, 10, controller.signal)
          : Promise.resolve([]),
      );
    }
    void Promise.allSettled(tasks).then((results) => {
      if (!mounted) return;
      if (results[0]?.status === "fulfilled") {
        setTreasurySnap(results[0].value as TreasuryYieldCurveSnapshot);
      }
      if (results[1]?.status === "fulfilled") {
        setEtfSnap(results[1].value as SpotETFFlowsSnapshot);
      }
      if (results[2]?.status === "fulfilled") {
        setCotSnap(results[2].value as CFTCCOTSnapshot);
      }
      if (results[3]?.status === "fulfilled") {
        setBtcOnchain(results[3].value as BTCOnchainStatsSnapshot);
      }
      if (macroProp === undefined) {
        if (results[4]?.status === "fulfilled") {
          setLocalCohorts(results[4].value as CohortSnapshot);
        }
        if (results[5]?.status === "fulfilled") {
          setLocalMacro(results[5].value as MacroPoint[]);
        }
        if (results[6]?.status === "fulfilled") {
          setLocalSecFilings(results[6].value as SECFiling[]);
        }
      }
    });
    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core, core.mode, subTab, macroProp, seriesId, localCik, reloadNonce]);

  const [perps, setPerps] = useState<PerpsMatrixSnapshot | null>(null);
  const [hlIntel, setHlIntel] = useState<HyperliquidIntelSnapshot | null>(null);
  const [defi, setDefi] = useState<DeFiLlamaIntelSnapshot | null>(null);
  const [calendar, setCalendar] = useState<EconomicCalendarSnapshot | null>(
    null,
  );
  const [screener, setScreener] = useState<ScreenerHeatmapSnapshot | null>(
    null,
  );
  const [liqMap, setLiqMap] = useState<EstimatedLiqMapSnapshot | null>(null);
  const [seasonality, setSeasonality] = useState<SeasonalitySnapshot | null>(
    null,
  );
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (core.mode !== "ready" || subTab === "macro") {
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    let mounted = true;
    setLoading(true);

    const run = async () => {
      if (subTab === "perps") {
        const res = await fetchPerpsMatrix(core, 25, controller.signal);
        if (mounted) setPerps(res);
      } else if (subTab === "hl") {
        const res = await fetchHyperliquidIntel(
          core,
          "week",
          controller.signal,
        );
        if (mounted) setHlIntel(res);
      } else if (subTab === "defi") {
        const res = await fetchDeFiLlamaIntel(core, controller.signal);
        if (mounted) setDefi(res);
      } else if (subTab === "calendar") {
        const res = await fetchEconomicCalendar(core, 14, controller.signal);
        if (mounted) setCalendar(res);
      } else if (subTab === "screener") {
        const res = await fetchScreenerHeatmap(core, controller.signal);
        if (mounted) setScreener(res);
      } else if (subTab === "liqmap") {
        const res = await fetchEstimatedLiqMap(
          core,
          venue,
          symbol,
          controller.signal,
        );
        if (mounted) setLiqMap(res);
      } else if (subTab === "seasonality") {
        const res = await fetchSeasonality(
          core,
          venue,
          symbol,
          controller.signal,
        );
        if (mounted) setSeasonality(res);
      }
    };

    run()
      .catch(() => {})
      .finally(() => {
        if (mounted) setLoading(false);
      });

    return () => {
      mounted = false;
      controller.abort();
    };
  }, [core, core.mode, subTab, venue, symbol, reloadNonce]);

  const sortedPerps = useMemo(() => {
    const rows = [...(perps?.rows ?? [])];
    rows.sort((a: PerpsMatrixRow, b: PerpsMatrixRow) => {
      switch (perpsSort) {
        case "oi":
          return b.openInterestUsd - a.openInterestUsd;
        case "funding":
          return Math.abs(b.fundingAprPct) - Math.abs(a.fundingAprPct);
        case "change":
          return b.change24hPct - a.change24hPct;
        default:
          return b.volume24hUsd - a.volume24hUsd;
      }
    });
    return rows;
  }, [perps, perpsSort]);

  const allIntelTabs: { id: IntelSubTab; label: string }[] = [
    { id: "perps", label: "Perps" },
    { id: "hl", label: "HL" },
    { id: "defi", label: "DeFi" },
    { id: "calendar", label: "Calendar" },
    { id: "screener", label: "Screener" },
    { id: "liqmap", label: "Liq Map" },
    { id: "seasonality", label: "Seasonality" },
    { id: "macro", label: "Macro" },
  ];
  const intelTabs =
    allowedTabs && allowedTabs.length > 0
      ? allowedTabs
          .map((id) => allIntelTabs.find((x) => x.id === id))
          .filter((x): x is { id: IntelSubTab; label: string } => Boolean(x))
      : allIntelTabs;

  const handleTriggerMacroGate = (ev: EconomicCalendarEvent) => {
    if (onCreateMacroTaskGate) {
      onCreateMacroTaskGate(ev);
      return;
    }
    try {
      sessionStorage.setItem(
        "fased.task.draft.v1",
        JSON.stringify({
          name: `${symbol} ${ev.shortLabel} Risk Gate`,
          goalDomain: "trading",
          goalObjective: `Pause live trading around ${ev.title}`,
          scheduleKind: "interval",
          intervalSec: 60,
          venue,
          symbol,
          macroBlackoutMin: 30,
        }),
      );
      window.location.hash = "#tasks";
    } catch {
      /* ignore storage errors */
    }
  };

  return (
    <div
      className={`trade-pane-body trd-intel-hub ${isFull ? "is-full" : ""}`}
      data-testid="market-intel-hub"
    >
      {intelTabs.length > 1 && (
        <div
          className="trd-intel-subnav"
          role="tablist"
          aria-label={t("Market Intel")}
        >
          {intelTabs.map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={subTab === item.id}
              data-testid={`intel-subtab-${item.id}`}
              className={`trade-venue-filter-btn ${subTab === item.id ? "is-selected" : ""}`}
              onClick={() => setSubTab(item.id)}
            >
              {t(item.label)}
            </button>
          ))}
        </div>
      )}

      {subTab === "perps" && (
        <div className="trd-intel-section" data-testid="intel-view-perps">
          <div className="trd-intel-kpis mono">
            <span>
              {t("OI")}: ${formatCompactVolume(perps?.totalOiUsd ?? 0)}
            </span>
            <span>
              {t("24h Vol")}: ${formatCompactVolume(perps?.totalVolumeUsd ?? 0)}
            </span>
            <span>
              {t("Fund")}:{" "}
              {`${(perps?.avgFundingApr ?? 0) >= 0 ? "+" : ""}${(perps?.avgFundingApr ?? 0).toFixed(1)}%`}
            </span>
          </div>
          <div className="trd-intel-table">
            <div className="trd-intel-thead">
              <span>{t("Symbol")}</span>
              <span>{t("Price")}</span>
              <button
                type="button"
                className={perpsSort === "change" ? "is-selected" : ""}
                onClick={() => setPerpsSort("change")}
              >
                {t("24h")}
              </button>
              <button
                type="button"
                className={perpsSort === "funding" ? "is-selected" : ""}
                onClick={() => setPerpsSort("funding")}
              >
                {t("Fund")}
              </button>
              <button
                type="button"
                className={perpsSort === "oi" ? "is-selected" : ""}
                onClick={() => setPerpsSort("oi")}
              >
                {t("OI")}
              </button>
              <button
                type="button"
                className={perpsSort === "volume" ? "is-selected" : ""}
                onClick={() => setPerpsSort("volume")}
              >
                {t("Vol")}
              </button>
            </div>
            {sortedPerps.slice(0, isFull ? 25 : 16).map((r) => (
              <button
                key={`${r.venue}:${r.symbol}`}
                type="button"
                className="trd-intel-trow mono"
                onClick={() => onSelectSymbol?.(r.venue, r.symbol)}
              >
                <strong>{r.symbol}</strong>
                <span>{formatMarketPrice(r.markPrice)}</span>
                <span className={r.change24hPct >= 0 ? "wt-pos" : "wt-neg"}>
                  {r.change24hPct >= 0 ? "+" : ""}
                  {r.change24hPct.toFixed(2)}%
                </span>
                <span className={r.fundingAprPct >= 0 ? "wt-pos" : "wt-neg"}>
                  {r.fundingAprPct >= 0 ? "+" : ""}
                  {r.fundingAprPct.toFixed(1)}%
                </span>
                <span>${formatCompactVolume(r.openInterestUsd)}</span>
                <span>${formatCompactVolume(r.volume24hUsd)}</span>
              </button>
            ))}
            {sortedPerps.length === 0 && !loading && (
              <div className="trade-pane-empty">{t("Unavailable")}</div>
            )}
          </div>
        </div>
      )}

      {subTab === "hl" && (
        <div className="trd-intel-section" data-testid="intel-view-hl">
          <div className="trd-intel-kpis mono">
            <span>
              {t("Vault TVL")}: $
              {formatCompactVolume(hlIntel?.totalTvlUsd ?? 0)}
            </span>
          </div>
          <ul className="trade-intel-list">
            {(hlIntel?.vaults ?? []).slice(0, isFull ? 12 : 6).map((v) => (
              <li key={v.vaultAddress}>
                <span>
                  {v.isHlp ? "HLP · " : ""}
                  {v.name}
                </span>
                <span className="mono">
                  ${formatCompactVolume(v.tvlUsd)} ·{" "}
                  <span className={v.aprPct >= 0 ? "wt-pos" : "wt-neg"}>
                    {v.aprPct.toFixed(1)}%
                  </span>
                </span>
              </li>
            ))}
          </ul>
          <h4 className="trd-intel-subhead">{t("Cohorts")}</h4>
          <ul className="trade-intel-list">
            {(hlIntel?.cohorts?.entries ?? cohorts?.entries ?? [])
              .slice(0, 6)
              .map((c) => (
                <li key={c.address}>
                  <span>
                    #{c.rank} {c.displayName || c.address.slice(0, 10)}
                  </span>
                  <span className="mono">
                    ${formatCompactVolume(c.accountValue)} ·{" "}
                    {(c.weekRoi * 100).toFixed(1)}%
                  </span>
                </li>
              ))}
          </ul>
        </div>
      )}

      {subTab === "defi" && (
        <div className="trd-intel-section" data-testid="intel-view-defi">
          <div className="trd-intel-kpis mono">
            <span>
              {t("TVL")}: ${formatCompactVolume(defi?.totalTvlUsd ?? 0)}
            </span>
            <span>
              {t("Stables")}: ${formatCompactVolume(defi?.totalStableUsd ?? 0)}
            </span>
            {(defi?.dexVolume24hUsd ?? 0) > 0 && (
              <span>
                {t("DEX 24h")}: ${formatCompactVolume(defi!.dexVolume24hUsd!)}
              </span>
            )}
            {(defi?.fees24hUsd ?? 0) > 0 && (
              <span>
                {t("Fees 24h")}: ${formatCompactVolume(defi!.fees24hUsd!)}
              </span>
            )}
          </div>
          <h4 className="trd-intel-subhead">{t("Chains")}</h4>
          <ul className="trade-intel-list">
            {(defi?.chains ?? []).slice(0, isFull ? 12 : 6).map((ch) => (
              <li key={ch.name}>
                <span>{ch.name}</span>
                <span className="mono">
                  ${formatCompactVolume(ch.tvlUsd)} ({ch.sharePct.toFixed(1)}%)
                </span>
              </li>
            ))}
          </ul>
          <h4 className="trd-intel-subhead">{t("Protocols")}</h4>
          <ul className="trade-intel-list">
            {(defi?.protocols ?? []).slice(0, 6).map((pr) => (
              <li key={pr.name}>
                <span>
                  {pr.name}{" "}
                  {pr.category ? (
                    <small className="subtle">· {pr.category}</small>
                  ) : null}
                </span>
                <span className="mono">
                  ${formatCompactVolume(pr.tvlUsd)} ·{" "}
                  <span className={pr.change7dPct >= 0 ? "wt-pos" : "wt-neg"}>
                    {pr.change7dPct >= 0 ? "+" : ""}
                    {pr.change7dPct.toFixed(1)}%
                  </span>
                </span>
              </li>
            ))}
          </ul>
          {(defi?.topDexes?.length ?? 0) > 0 && (
            <>
              <h4 className="trd-intel-subhead">{t("Top DEX Volume (24h)")}</h4>
              <ul className="trade-intel-list">
                {defi!.topDexes!.slice(0, 5).map((dx) => (
                  <li key={dx.name}>
                    <span>{dx.name}</span>
                    <span className="mono">
                      ${formatCompactVolume(dx.volume24hUsd)} ·{" "}
                      <span
                        className={dx.change1dPct >= 0 ? "wt-pos" : "wt-neg"}
                      >
                        {dx.change1dPct >= 0 ? "+" : ""}
                        {dx.change1dPct.toFixed(1)}%
                      </span>
                    </span>
                  </li>
                ))}
              </ul>
            </>
          )}
          {(defi?.topFeeProtocols?.length ?? 0) > 0 && (
            <>
              <h4 className="trd-intel-subhead">
                {t("Top Protocol Fees (24h)")}
              </h4>
              <ul className="trade-intel-list">
                {defi!.topFeeProtocols!.slice(0, 5).map((fp) => (
                  <li key={fp.name}>
                    <span>
                      {fp.name}
                      {fp.category ? (
                        <small className="subtle"> · {fp.category}</small>
                      ) : null}
                    </span>
                    <span className="mono">
                      ${formatCompactVolume(fp.fees24hUsd)}
                    </span>
                  </li>
                ))}
              </ul>
            </>
          )}
          <h4 className="trd-intel-subhead">{t("Stablecoins")}</h4>
          <ul className="trade-intel-list">
            {(defi?.stablecoins ?? []).slice(0, 4).map((st) => (
              <li key={st.symbol}>
                <span>
                  {st.symbol} · {st.name}
                </span>
                <span className="mono">
                  ${formatCompactVolume(st.supplyUsd)} ·{" "}
                  <span className={st.change7dPct >= 0 ? "wt-pos" : "wt-neg"}>
                    {st.change7dPct >= 0 ? "+" : ""}
                    {st.change7dPct.toFixed(2)}%
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}

      {subTab === "calendar" && (
        <div className="trd-intel-section" data-testid="intel-view-calendar">
          <div className="trd-cal-list">
            {(calendar?.events ?? []).map((ev) => (
              <div
                key={ev.id}
                className={`trd-cal-row ${ev.impact === "high" ? "is-high" : ""}`}
              >
                <span className="trd-cal-time mono">
                  {formatShortTimeUTC(ev.time)}
                </span>
                <span
                  className={`trade-source-pill mono ${ev.impact === "high" ? "is-danger" : ""}`}
                >
                  {ev.shortLabel}
                </span>
                <span className="trd-cal-title">
                  {ev.title}
                  {ev.forecast || ev.previous ? (
                    <small className="subtle mono">
                      {" "}
                      {ev.forecast ? `F:${ev.forecast}` : ""}{" "}
                      {ev.previous ? `P:${ev.previous}` : ""}
                    </small>
                  ) : null}
                </span>
                <button
                  type="button"
                  className="trade-mini-btn"
                  title={t("Macro blackout (min)")}
                  onClick={() => handleTriggerMacroGate(ev)}
                >
                  <Shield size={11} aria-hidden="true" />
                  <span>{t("Gate")}</span>
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {subTab === "screener" && (
        <div className="trd-intel-section" data-testid="intel-view-screener">
          <div className="trd-screener-sectors">
            {(screener?.sectors ?? []).map((sec) => (
              <div
                key={sec.sector}
                className={`trd-sector-tile ${sec.avgChangePct >= 0 ? "is-pos" : "is-neg"}`}
              >
                <strong>{sec.sector}</strong>
                <span
                  className={`mono ${sec.avgChangePct >= 0 ? "wt-pos" : "wt-neg"}`}
                >
                  {sec.avgChangePct >= 0 ? "+" : ""}
                  {sec.avgChangePct.toFixed(2)}%
                </span>
              </div>
            ))}
          </div>
          <div className="trd-screener-grid">
            {(screener?.assets ?? []).map((asset) => {
              const clickable = Boolean(
                onSelectSymbol && asset.venue && asset.chartSymbol,
              );
              return (
                <button
                  key={`${asset.sector}:${asset.symbol}`}
                  type="button"
                  disabled={!clickable}
                  className={`trd-heatmap-cell ${asset.change24hPct >= 0 ? "is-pos" : "is-neg"}`}
                  onClick={() => {
                    if (clickable && asset.venue && asset.chartSymbol) {
                      onSelectSymbol?.(asset.venue, asset.chartSymbol);
                    }
                  }}
                >
                  <span className="trd-heatmap-sym">
                    <strong>{asset.symbol}</strong>
                    <small className="subtle">{asset.sector}</small>
                  </span>
                  <span className="mono">{formatMarketPrice(asset.price)}</span>
                  <span
                    className={`mono ${asset.change24hPct >= 0 ? "wt-pos" : "wt-neg"}`}
                  >
                    {asset.change24hPct >= 0 ? "+" : ""}
                    {asset.change24hPct.toFixed(2)}%
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      )}

      {subTab === "liqmap" && (
        <div className="trd-intel-section" data-testid="intel-view-liqmap">
          <div className="trd-intel-kpis mono">
            <span>
              {symbol} {t("Mark")}: {formatMarketPrice(liqMap?.markPrice ?? 0)}
            </span>
            <span className="wt-pos">
              {t("Long")}: ${formatCompactVolume(liqMap?.totalLongLiqUsd ?? 0)}
            </span>
            <span className="wt-neg">
              {t("Short")}: $
              {formatCompactVolume(liqMap?.totalShortLiqUsd ?? 0)}
            </span>
          </div>
          <div className="trd-liqmap-bars">
            {(liqMap?.buckets ?? [])
              .filter((b) => b.longLiqUsd + b.shortLiqUsd > 0)
              .slice()
              .reverse()
              .map((b, idx) => {
                const tot = b.longLiqUsd + b.shortLiqUsd;
                const pct =
                  liqMap && liqMap.maxBucketUsd > 0
                    ? Math.min(
                        100,
                        Math.max(4, (tot / liqMap.maxBucketUsd) * 100),
                      )
                    : 0;
                const isLong = b.longLiqUsd >= b.shortLiqUsd;
                return (
                  <div key={`${b.price}-${idx}`} className="trd-liqmap-row">
                    <span className="mono">{formatMarketPrice(b.price)}</span>
                    <span className="trade-options-bar-track">
                      <span
                        className={`trade-options-bar-fill ${isLong ? "is-ok" : "is-danger"}`}
                        style={{ width: `${pct}%` }}
                      />
                    </span>
                    <span className="mono">
                      ${formatCompactVolume(tot)}{" "}
                      {b.tierLabel ? (
                        <small className="subtle">{b.tierLabel}</small>
                      ) : null}
                    </span>
                  </div>
                );
              })}
          </div>
        </div>
      )}

      {subTab === "seasonality" && (
        <div className="trd-intel-section" data-testid="intel-view-seasonality">
          <div className="trd-season-months">
            {(seasonality?.monthly ?? []).map((m) => (
              <div
                key={m.month}
                className={`trd-season-cell ${m.avgRetPct > 0 ? "is-pos" : m.avgRetPct < 0 ? "is-neg" : ""}`}
                title={`${m.label}: ${m.avgRetPct.toFixed(2)}% (${m.samples}d)`}
              >
                <small>{m.label}</small>
                <span
                  className={`mono ${m.avgRetPct >= 0 ? "wt-pos" : "wt-neg"}`}
                >
                  {m.avgRetPct >= 0 ? "+" : ""}
                  {m.avgRetPct.toFixed(2)}%
                </span>
              </div>
            ))}
          </div>
          <h4 className="trd-intel-subhead">{t("UTC Session Heatmap")}</h4>
          <div className="trd-season-grid">
            {["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map(
              (day, wd) => (
                <div key={day} className="trd-season-row">
                  <span className="trd-season-day subtle">{t(day)}</span>
                  {(seasonality?.hourly ?? [])
                    .filter((c) => c.weekday === wd)
                    .map((cell) => (
                      <span
                        key={`${wd}-${cell.blockStart}`}
                        className={`trd-season-blk mono ${cell.avgRetBps > 0 ? "is-pos" : cell.avgRetBps < 0 ? "is-neg" : ""}`}
                        title={`${day} ${cell.blockLabel} UTC: ${cell.avgRetBps.toFixed(1)} bps (${cell.winRatePct.toFixed(0)}% win)`}
                      >
                        {cell.avgRetBps >= 0 ? "+" : ""}
                        {cell.avgRetBps.toFixed(0)}
                      </span>
                    ))}
                </div>
              ),
            )}
          </div>
        </div>
      )}

      {subTab === "macro" && (
        <MacroIntelTabView
          t={t}
          cohorts={cohorts}
          macro={macro}
          seriesId={seriesId}
          onSelectSeries={onSelectSeries}
          cikDraft={cikDraft}
          onCikDraftChange={onCikDraftChange}
          onCommitCIK={onCommitCIK}
          secFilings={secFilings}
          treasury={treasurySnap}
          etfFlows={etfSnap}
          cot={cotSnap}
          btcOnchain={btcOnchain}
        />
      )}
    </div>
  );
}
