import "./TradeWorkspace.css";
import "./HubWorkspaces.css";
import "./JournalWorkspace.css";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { BookOpen, CandlestickChart, Sparkles, Zap } from "../icons";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { WorkspaceTelemetry } from "../components/WorkspaceTelemetry";
import { TradeJournalTab } from "../components/trade/TradeJournalTab";
import type { UnifiedOpenPosition } from "../components/trade/trade-journal-analytics";
import {
  stageTradeChartHandoff,
  type IdeaRecord,
  type JournalEntry,
} from "../quantlab-desk";
import { getTradeState } from "../trade-engine";
import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
} from "../trade-workspaces";
import { fetchVenueAccountPositions, listVenueAccounts } from "../wallets";

const SOLANA_MINT_RE = /^[1-9A-HJ-NP-Za-km-z]{32,48}$/;

function normalizeReplayVenue(venue: string, symbol: string): string {
  const clean = (venue || "").trim().toLowerCase();
  if (clean && clean !== "paper" && clean !== "csv" && clean !== "manual") {
    return clean;
  }
  if (SOLANA_MINT_RE.test(symbol.trim()) && /[a-z]/.test(symbol.trim())) {
    return "solana";
  }
  return "hyperliquid";
}

function readActiveTradeSymbol(): string {
  try {
    const store = loadTradeWorkspaceStore(
      typeof window !== "undefined" ? window.localStorage : null,
    );
    const cfg = getActiveWorkspace(store).config;
    const tile =
      cfg.tiles.find((item) => item.id === cfg.activeTileId) ?? cfg.tiles[0];
    if (tile?.symbol) return tile.symbol;
  } catch {
    // Fallback to BTC.
  }
  return "BTC";
}

export function JournalWorkspace() {
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const pageRef = useRef<HTMLDivElement>(null);
  const [activeView, setActiveView] = useState<"overview" | "ideas">(
    "overview",
  );
  const [ideasCount, setIdeasCount] = useState(0);
  const [startingEquityUsd, setStartingEquityUsd] = useState<
    number | undefined
  >(undefined);
  const [livePositions, setLivePositions] = useState<UnifiedOpenPosition[]>([]);
  const [loadingPositions, setLoadingPositions] = useState(false);

  const defaultSymbol = useMemo(() => readActiveTradeSymbol(), []);

  const loadUnifiedPositions = useCallback(async () => {
    if (core.mode !== "ready") return;
    setLoadingPositions(true);
    try {
      const [tradeSnap, venueRes] = await Promise.all([
        getTradeState(core).catch(() => null),
        listVenueAccounts(core).catch(() => ({ accounts: [], count: 0 })),
      ]);

      const cap =
        tradeSnap?.paperAccount?.initialCapitalUsd ||
        tradeSnap?.paperAccount?.equityUsd ||
        0;
      if (Number.isFinite(cap) && cap > 0) {
        setStartingEquityUsd(cap);
      }

      const unified: UnifiedOpenPosition[] = [];
      for (const p of tradeSnap?.paperPositions ?? []) {
        if (p.status !== "open" || !(p.quantity > 0)) continue;
        const margin = p.isolatedMarginUsd > 0 ? p.isolatedMarginUsd : 0;
        const roePct =
          margin > 0 ? (p.unrealizedPnlUsd / margin) * 100 : undefined;
        unified.push({
          key: `paper:${p.id}`,
          mode: "paper",
          accountId: "paper",
          accountLabel: t("Paper Account"),
          venue: p.venue || "hyperliquid",
          symbol: p.symbol,
          side:
            (p.side || "").toLowerCase() === "sell" ||
            (p.side || "").toLowerCase() === "short"
              ? "short"
              : "long",
          size: p.quantity,
          entryPrice: p.entryPrice,
          markPrice: p.markPrice || p.entryPrice,
          unrealizedPnlUsd: p.unrealizedPnlUsd,
          roePct,
          leverage: p.leverage,
          marginMode: p.marginMode,
        });
      }

      const activeVenues = (venueRes.accounts ?? []).filter(
        (acct) =>
          (acct.venue === "hyperliquid" || acct.venue === "lighter") &&
          !acct.policy?.frozen,
      );
      const venuePositionResults = await Promise.all(
        activeVenues.map(async (acct) => {
          try {
            const res = await fetchVenueAccountPositions(core, acct.id);
            return { acct, positions: res.positions ?? [] };
          } catch {
            return { acct, positions: [] };
          }
        }),
      );
      for (const { acct, positions } of venuePositionResults) {
        const isTestnet = (acct.network || "").toLowerCase() === "testnet";
        for (const vp of positions) {
          if (!Number.isFinite(vp.quantity) || Math.abs(vp.quantity) <= 0) {
            continue;
          }
          const sideLow = (vp.side || "").toLowerCase();
          unified.push({
            key: `venue:${acct.id}:${vp.symbol}`,
            mode: isTestnet ? "testnet" : "live",
            accountId: `venue:${acct.id}`,
            accountLabel: acct.name || venueDisplayNameShort(acct.venue),
            venue: vp.venue || acct.venue || "hyperliquid",
            symbol: vp.symbol,
            side:
              sideLow === "short" || sideLow === "sell" || vp.quantity < 0
                ? "short"
                : "long",
            size: Math.abs(vp.quantity),
            entryPrice: vp.entryPrice,
            markPrice: vp.markPrice || vp.entryPrice,
            unrealizedPnlUsd: vp.unrealizedPnl,
            roePct:
              typeof vp.returnOnEquity === "number"
                ? vp.returnOnEquity * 100
                : undefined,
            leverage: vp.leverage,
            marginMode: vp.marginMode,
          });
        }
      }

      setLivePositions(unified);
    } finally {
      setLoadingPositions(false);
    }
  }, [core, t]);

  useEffect(() => {
    void loadUnifiedPositions();
  }, [loadUnifiedPositions]);

  function handleReplayOnChart(
    venue: string,
    symbol: string,
    entry?: JournalEntry,
  ) {
    const sym = symbol || entry?.symbol || defaultSymbol;
    stageTradeChartHandoff({
      kind: "replay_journal",
      venue: normalizeReplayVenue(venue || entry?.venue || "", sym),
      symbol: sym,
      entry,
    });
    navigate("trade");
  }

  function handleOpenPositionInTrade(pos: UnifiedOpenPosition) {
    stageTradeChartHandoff({
      kind: "open_position",
      accountId: pos.accountId,
      venue: normalizeReplayVenue(pos.venue, pos.symbol),
      symbol: pos.symbol,
    });
    navigate("trade");
  }

  function handleSendIdeaToTicket(idea: IdeaRecord) {
    stageTradeChartHandoff({
      kind: "prefill_idea",
      venue: normalizeReplayVenue(idea.venue, idea.symbol),
      symbol: idea.symbol,
      side: idea.bias === "short" ? "sell" : "buy",
      entryPrice: idea.entryPrice,
      stopPrice: idea.invalidationPrice,
      targetPrice: idea.targetPrice,
      timeframe: idea.timeframe,
      title: idea.title,
    });
    navigate("trade");
  }

  return (
    <section
      className="wt wt-pane-shell hub-shell jrn-shell"
      aria-label={t("Journal")}
    >
      <h1 className="sr-only">{t("Journal")}</h1>

      <header className="wt-subbar">
        <div
          className="jrn-subbar-tabs"
          role="tablist"
          aria-label={t("Journal")}
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeView === "overview"}
            data-testid="journal-tab-overview"
            className={`jrn-subtab ${activeView === "overview" ? "is-active" : ""}`}
            onClick={() => setActiveView("overview")}
          >
            <BookOpen size={14} aria-hidden="true" />
            <span>{t("Journal")}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeView === "ideas"}
            data-testid="journal-tab-ideas"
            className={`jrn-subtab ${activeView === "ideas" ? "is-active" : ""}`}
            onClick={() => setActiveView("ideas")}
          >
            <Sparkles size={14} aria-hidden="true" />
            <span>{t("Ideas & Playbook")}</span>
            {ideasCount > 0 && (
              <span className="jrn-subtab-count mono">{ideasCount}</span>
            )}
          </button>
        </div>

        <div className="wt-subbar-actions">
          <button
            type="button"
            className="f-icon-btn"
            data-testid="journal-open-trade-btn"
            aria-label={t("Trade")}
            title={t("Trade")}
            onClick={() => navigate("trade")}
          >
            <CandlestickChart size={14} aria-hidden="true" />
          </button>
          <button
            type="button"
            className="f-icon-btn"
            data-testid="journal-open-strategies-btn"
            aria-label={t("Strategies")}
            title={t("Strategies")}
            onClick={() => navigate("strategies")}
          >
            <Zap size={14} aria-hidden="true" />
          </button>
        </div>
      </header>

      <div className="jrn-page" ref={pageRef}>
        <TradeJournalTab
          defaultSymbol={defaultSymbol}
          startingEquityUsd={startingEquityUsd}
          activeView={activeView}
          livePositions={livePositions}
          loadingPositions={loadingPositions}
          onRefreshPositions={() => void loadUnifiedPositions()}
          onOpenPositionInTrade={handleOpenPositionInTrade}
          onSendIdeaToTicket={handleSendIdeaToTicket}
          onIdeasCountChange={setIdeasCount}
          onReplayOnChart={handleReplayOnChart}
        />
      </div>

      <WorkspaceTelemetry
        left={<span className="wt-tbar-item">{t("Journal")}</span>}
      />
    </section>
  );
}

function venueDisplayNameShort(venue: string): string {
  const v = (venue || "").trim().toLowerCase();
  if (v === "hyperliquid") return "Hyperliquid";
  if (v === "lighter") return "Lighter";
  return v ? v.toUpperCase() : "API";
}
