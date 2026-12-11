import { memo, useMemo } from "react";
import { CandlestickChart, Grid2x2 } from "../../icons";
import { useLivePrice } from "../../live-price-store";
import type { Instrument, PerpsMatrixSnapshot } from "../../market-data";
import {
  baseTickerFromSymbol,
  formatSignedPct,
  type IntelEvent,
  type TapeTickerPulse,
} from "../../news";
import { cleanDisplayTicker } from "../../unified-markets";
import { AssetBadge } from "./NewsVisualAtoms";

export interface MatrixRow {
  symbol: string;
  label: string;
  venue: string;
  price?: number;
  change24hPct: number;
  toneScore: number;
  storyCount: number;
  fundingAprPct?: number;
  signal: "early_bull" | "early_bear" | "priced_in" | "aligned" | "quiet";
}

export function classifyDivergenceSignal(
  change24hPct: number,
  toneScore: number,
  storyCount: number,
): MatrixRow["signal"] {
  if (storyCount === 0) return "quiet";
  if (toneScore >= 0.2 && change24hPct < 1.2) return "early_bull";
  if (toneScore <= -0.2 && change24hPct > -1.2) return "early_bear";
  if (
    (toneScore >= 0.2 && change24hPct >= 5) ||
    (toneScore <= -0.2 && change24hPct <= -5)
  ) {
    return "priced_in";
  }
  if (
    (toneScore >= 0.15 && change24hPct >= 1.2) ||
    (toneScore <= -0.15 && change24hPct <= -1.2)
  ) {
    return "aligned";
  }
  return "quiet";
}

export interface AssetCatalystMatrixProps {
  t: (key: string) => string;
  instruments: Instrument[];
  perpsMatrix: PerpsMatrixSnapshot | null;
  marketTape?: TapeTickerPulse[];
  events: IntelEvent[];
  filterSymbols?: Set<string>;
  onOpenTickerChart: (
    symbol: string,
    sentiment?: string,
    venue?: string,
  ) => void;
  onQuickTrade: (opts: {
    symbol: string;
    venue?: string;
    sentiment?: string;
    label?: string;
    markPrice?: number;
    change24hPct?: number;
  }) => void;
}

function formatPriceSmart(px?: number): string {
  if (typeof px !== "number" || !Number.isFinite(px) || px <= 0) return "—";
  if (px >= 1000) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 1 })}`;
  }
  if (px >= 1) {
    return `$${px.toLocaleString("en-US", { maximumFractionDigits: 3 })}`;
  }
  return `$${px.toPrecision(4)}`;
}

const DEFAULT_CORE_ASSETS = [
  "BTC",
  "ETH",
  "SOL",
  "HYPE",
  "NVDA",
  "SPY",
  "GOLD",
  "USOIL",
];

export function AssetCatalystMatrix({
  t,
  instruments,
  perpsMatrix,
  marketTape,
  events,
  filterSymbols,
  onOpenTickerChart,
  onQuickTrade,
}: AssetCatalystMatrixProps) {
  const rows = useMemo<MatrixRow[]>(() => {
    const noisyStop = new Set([
      "THE",
      "AND",
      "FOR",
      "ALL",
      "ARE",
      "NOT",
      "YOU",
      "NEW",
      "NOW",
      "HAS",
      "WAS",
      "OUT",
      "BUY",
      "ITS",
      "ONE",
    ]);
    const instByBase = new Map<string, Instrument>();
    for (const inst of instruments) {
      const base = cleanDisplayTicker(inst.symbol, inst.base);
      if (!base || noisyStop.has(base)) continue;
      const cur = instByBase.get(base);
      if (!cur || (inst.volume24hUsd ?? 0) > (cur.volume24hUsd ?? 0)) {
        instByBase.set(base, inst);
      }
    }

    const fundingByBase = new Map<string, number>();
    for (const r of perpsMatrix?.rows ?? []) {
      const base = baseTickerFromSymbol(r.symbol);
      if (base && !fundingByBase.has(base)) {
        fundingByBase.set(base, r.fundingAprPct);
      }
    }

    const storyByBase = new Map<
      string,
      { count: number; bull: number; bear: number }
    >();
    for (const ev of events) {
      for (const raw of ev.tickers ?? []) {
        const base = baseTickerFromSymbol(raw);
        if (!base || noisyStop.has(base)) continue;
        const cur = storyByBase.get(base) ?? { count: 0, bull: 0, bear: 0 };
        cur.count += 1;
        if (ev.sentiment === "bullish") cur.bull += 1;
        else if (ev.sentiment === "bearish") cur.bear += 1;
        storyByBase.set(base, cur);
      }
    }

    const tapeByBase = new Map<string, TapeTickerPulse>();
    for (const tp of marketTape ?? []) {
      const base = baseTickerFromSymbol(tp.symbol);
      if (base && !noisyStop.has(base) && !tapeByBase.has(base)) {
        tapeByBase.set(base, tp);
      }
    }

    const candidateSet = new Set<string>();
    if (filterSymbols && filterSymbols.size > 0) {
      for (const s of filterSymbols) {
        if (!noisyStop.has(s)) candidateSet.add(s);
      }
    } else {
      for (const b of tapeByBase.keys()) candidateSet.add(b);
      for (const b of storyByBase.keys()) candidateSet.add(b);
      for (const b of DEFAULT_CORE_ASSETS) candidateSet.add(b);
    }

    const out: MatrixRow[] = [];
    for (const base of candidateSet) {
      const inst = instByBase.get(base);
      const tp = tapeByBase.get(base);
      const st = storyByBase.get(base);
      if (!inst && !tp && !st) continue;
      const storyCount = Math.max(st?.count ?? 0, tp?.storyCount ?? 0);
      const toneScore =
        tp && tp.storyCount > 0
          ? tp.toneScore
          : st && st.count > 0
            ? (st.bull - st.bear) / st.count
            : 0;
      const chg =
        typeof inst?.change24hPct === "number" &&
        Number.isFinite(inst.change24hPct)
          ? inst.change24hPct
          : (tp?.change24hPct ?? 0);
      out.push({
        symbol: inst?.symbol || base,
        label: base,
        venue: inst?.venue || "hyperliquid",
        price: inst?.markPrice ?? tp?.lastPrice,
        change24hPct: chg,
        toneScore,
        storyCount,
        fundingAprPct: fundingByBase.get(base),
        signal: classifyDivergenceSignal(chg, toneScore, storyCount),
      });
    }

    return out
      .sort((a, b) => {
        if (b.storyCount !== a.storyCount) return b.storyCount - a.storyCount;
        return Math.abs(b.change24hPct) - Math.abs(a.change24hPct);
      })
      .slice(0, 10);
  }, [instruments, perpsMatrix, marketTape, events, filterSymbols]);

  function signalLabel(sig: MatrixRow["signal"]): {
    text: string;
    cls: string;
  } {
    switch (sig) {
      case "early_bull":
        return { text: t("Early Bull"), cls: "is-bull" };
      case "early_bear":
        return { text: t("Early Bear"), cls: "is-bear" };
      case "priced_in":
        return { text: t("Priced In"), cls: "is-warn" };
      case "aligned":
        return { text: t("Aligned"), cls: "is-accent" };
      default:
        return { text: "—", cls: "" };
    }
  }

  return (
    <article
      className="f-panel nws-cmd-card nws-vis-card"
      data-testid="terminal-panel-matrix"
    >
      <div className="nws-cmd-card-head">
        <strong className="nws-cmd-card-title">
          <Grid2x2 size={13} aria-hidden="true" />
          <span>{t("Asset × Catalyst Matrix")}</span>
        </strong>
      </div>

      {rows.length === 0 ? (
        <p className="nws-empty-inline">{t("No market data yet")}</p>
      ) : (
        <div className="nws-matrix-scroll">
          <table className="nws-matrix-table">
            <thead>
              <tr>
                <th>{t("Symbol")}</th>
                <th>{t("Price")}</th>
                <th>{t("24h %")}</th>
                <th>{t("Tone")}</th>
                <th>{t("Velocity")}</th>
                <th>{t("Funding")}</th>
                <th>{t("Signal")}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <LiveMatrixRow
                  key={`${row.venue}-${row.label}`}
                  row={row}
                  t={t}
                  signalLabel={signalLabel}
                  onOpenTickerChart={onOpenTickerChart}
                  onQuickTrade={onQuickTrade}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
    </article>
  );
}

const LiveMatrixRow = memo(function LiveMatrixRow({
  row,
  t,
  signalLabel,
  onOpenTickerChart,
  onQuickTrade,
}: {
  row: MatrixRow;
  t: (k: string) => string;
  signalLabel: (sig: MatrixRow["signal"]) => { text: string; cls: string };
  onOpenTickerChart: AssetCatalystMatrixProps["onOpenTickerChart"];
  onQuickTrade: AssetCatalystMatrixProps["onQuickTrade"];
}) {
  const live = useLivePrice(row.venue, row.symbol);
  const price = live?.price ?? row.price;
  const chg = live?.change24hPct ?? row.change24hPct;
  const sig = signalLabel(
    classifyDivergenceSignal(chg, row.toneScore, row.storyCount),
  );
  const sent =
    row.toneScore > 0.1
      ? "bullish"
      : row.toneScore < -0.1
        ? "bearish"
        : "neutral";
  return (
    <tr>
      <td>
        <button
          type="button"
          className="nws-cmd-wl-sym"
          onClick={() => onOpenTickerChart(row.symbol, sent, row.venue)}
        >
          <AssetBadge
            symbol={row.symbol}
            venue={row.venue}
            label={row.label}
            size="sm"
          />
          <strong>{row.label}</strong>
        </button>
      </td>
      <td className="f-mono">{formatPriceSmart(price)}</td>
      <td
        className={`f-mono nws-heat-cell ${chg >= 3 ? "is-bull is-heat-bull-strong" : chg > 0.15 ? "is-bull is-heat-bull" : chg <= -3 ? "is-bear is-heat-bear-strong" : chg < -0.15 ? "is-bear is-heat-bear" : ""}`}
      >
        {formatSignedPct(chg)}
      </td>
      <td
        className={`f-mono nws-heat-cell ${row.storyCount > 0 && row.toneScore >= 0.35 ? "is-bull is-heat-bull-strong" : row.storyCount > 0 && row.toneScore > 0.1 ? "is-bull is-heat-bull" : row.storyCount > 0 && row.toneScore <= -0.35 ? "is-bear is-heat-bear-strong" : row.storyCount > 0 && row.toneScore < -0.1 ? "is-bear is-heat-bear" : ""}`}
      >
        {row.storyCount > 0
          ? `${row.toneScore >= 0 ? "+" : ""}${row.toneScore.toFixed(2)}`
          : "—"}
      </td>
      <td className="f-mono">
        {row.storyCount > 0 ? `${row.storyCount}` : "—"}
      </td>
      <td className="f-mono">
        {typeof row.fundingAprPct === "number"
          ? `${row.fundingAprPct >= 0 ? "+" : ""}${row.fundingAprPct.toFixed(0)}%`
          : "—"}
      </td>
      <td className={`f-mono nws-matrix-sig ${sig.cls}`}>{sig.text}</td>
      <td>
        <button
          type="button"
          className="f-icon-btn nws-row-trade-ico"
          title={`${t("Trade")} ${row.label}`}
          aria-label={`${t("Trade")} ${row.label}`}
          onClick={() =>
            onQuickTrade({
              symbol: row.symbol,
              venue: row.venue,
              sentiment: sent,
              label: row.label,
              markPrice: price,
              change24hPct: chg,
            })
          }
        >
          <CandlestickChart size={12} aria-hidden="true" />
        </button>
      </td>
    </tr>
  );
});
