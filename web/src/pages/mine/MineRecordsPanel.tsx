import { useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import {
  ExternalLink,
  Pause,
  Plus,
  RotateCcw,
  Search,
  Trash2,
} from "../../icons";
import type {
  ClaimableRoundItem,
  EntryHistoryItem,
  LeaderboardRound,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  SessionRecord,
  StakingOverviewResponse,
  StreakEntry,
} from "../../mining-lv1x";
import { RANGE_LABELS, RANGE_NAMES } from "../MineAllocationCurve";
import { formatBtcCompact, formatCompactNum } from "./MineLeftRail";
import type { FocusedMarketRound } from "./MineMarketChart";

const RANGE_TEXT = [
  "var(--wt-danger)",
  "var(--wt-warn)",
  "var(--wt-muted)",
  "var(--wt-ok)",
  "var(--wt-cyan-text)",
] as const;

export type RecordsTab = "active" | "rounds" | "claims" | "activity" | "market";

function shortSig(sig?: string): string {
  if (!sig) return "—";
  if (sig.length <= 12) return sig;
  return `${sig.slice(0, 5)}…${sig.slice(-5)}`;
}

function trimSol(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return "0";
  if (v >= 10) return v.toFixed(2).replace(/\.?0+$/, "");
  if (v >= 1) return v.toFixed(3).replace(/\.?0+$/, "");
  return v.toFixed(4).replace(/\.?0+$/, "");
}

function formatHmSec(sec?: number): string {
  if (!sec || !Number.isFinite(sec) || sec <= 0) return "—";
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(sec * 1000);
}

export interface MineClaimsPanelProps {
  portfolio: PortfolioResponse | null;
  staking: StakingOverviewResponse | null;
  currentSlot: number;
  focusedSlot?: number | null;
  selectedWalletId: string;
  busy: boolean;
  compact?: boolean;
  onClaimAsset: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: () => void;
  onClaimStakingBtc: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onSelectRound?: (slot: number | null) => void;
  onOpenLookup?: () => void;
}

export function MineClaimsPanel({
  portfolio,
  staking,
  currentSlot,
  focusedSlot = null,
  selectedWalletId,
  busy,
  compact = false,
  onClaimAsset,
  onClaimAll,
  onClaimStakingBtc,
  onCloseNonce,
  onSelectRound,
  onOpenLookup,
}: MineClaimsPanelProps) {
  const claimItems = portfolio?.claimItems ?? [];
  const viewedSlot = focusedSlot ?? currentSlot;
  const focusedItem = useMemo(
    () => claimItems.find((c) => c.roundSlot === viewedSlot) ?? null,
    [claimItems, viewedSlot],
  );

  const solReady = focusedItem
    ? focusedItem.solClaimed
      ? 0
      : Number(focusedItem.solLamports) / 1e9
    : (portfolio?.claimableSol ?? 0);
  const satReady = focusedItem
    ? Number(focusedItem.vestedSatAtoms) / 1e9
    : (portfolio?.vestedSat ?? portfolio?.claimableSat ?? 0);
  const btcReady = focusedItem
    ? focusedItem.btcClaimed
      ? 0
      : Number(focusedItem.btcAtoms) / 1e8
    : (portfolio?.claimableBtc ?? 0);
  const stakingBtcReady = staking?.claimableBtc ?? 0;
  const vestingPct = portfolio?.vestingProgressPct ?? 100;

  const claimableRoundCount = claimItems.filter(
    (c) =>
      (!c.solClaimed && Number(c.solLamports) > 0) ||
      Number(c.vestedSatAtoms) > 0 ||
      (!c.btcClaimed && Number(c.btcAtoms) > 0),
  ).length;
  const totalActions = claimableRoundCount + (stakingBtcReady > 0 ? 1 : 0);

  return (
    <div className="mine-claims-wrap">
      {!compact && (
        <div className="mine-claims-toolbar">
          <span className="mine-claims-round-tag">
            Round #{viewedSlot > 0 ? viewedSlot : "—"}
          </span>
          {focusedSlot !== null &&
            focusedSlot !== currentSlot &&
            onSelectRound && (
              <button
                type="button"
                className="mine-claims-tool-btn"
                onClick={() => onSelectRound(null)}
              >
                Live
              </button>
            )}
          {onOpenLookup && (
            <button
              type="button"
              className="mine-claims-tool-btn"
              onClick={onOpenLookup}
            >
              <Search size={12} aria-hidden="true" />
              <span>Lookup</span>
            </button>
          )}
        </div>
      )}

      <div className="mine-claims-summary">
        <dl className="mine-claims-metrics">
          <div>
            <dt>SOL ready</dt>
            <dd>{trimSol(solReady)}</dd>
          </div>
          <div>
            <dt>WENSAT ready</dt>
            <dd>{formatCompactNum(satReady, 1)}</dd>
          </div>
          <div>
            <dt>BTC ready</dt>
            <dd>{formatBtcCompact(btcReady)}</dd>
          </div>
        </dl>

        <button
          type="button"
          className="wt-btn-rose mine-claims-cta"
          disabled={
            busy ||
            !selectedWalletId ||
            (claimableRoundCount === 0 &&
              solReady <= 0 &&
              satReady <= 0 &&
              btcReady <= 0)
          }
          onClick={onClaimAll}
        >
          {busy
            ? "Claiming…"
            : claimableRoundCount > 1
              ? `Claim All (${claimableRoundCount} rounds)`
              : claimableRoundCount === 1
                ? `Claim Round #${claimItems[0].roundSlot}`
                : "Claim Rewards"}
        </button>

        {!compact && (
          <div className="mine-secondary-actions">
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || !selectedWalletId || solReady <= 0}
              onClick={() => onClaimAsset("sol", focusedItem ?? undefined)}
            >
              Claim SOL
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || !selectedWalletId || satReady <= 0}
              onClick={() => onClaimAsset("sat", focusedItem ?? undefined)}
            >
              Claim WENSAT
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || !selectedWalletId || btcReady <= 0}
              onClick={() => onClaimAsset("btc", focusedItem ?? undefined)}
            >
              Claim BTC
            </button>
          </div>
        )}

        {vestingPct < 100 && (
          <div className="mine-vesting-bar-wrap">
            <div className="mine-prog-row">
              <span>WENSAT vesting progress</span>
              <span>{vestingPct.toFixed(0)}%</span>
            </div>
            <div className="mine-prog-track">
              <div
                className="mine-prog-fill"
                style={{ width: `${Math.min(100, Math.max(0, vestingPct))}%` }}
              />
            </div>
          </div>
        )}

        {totalActions === 0 && (
          <p className="mine-claims-caption">
            {currentSlot > 0
              ? `Round #${currentSlot} settles before claims open.`
              : "No unclaimed rewards ready yet."}
          </p>
        )}
      </div>

      {claimItems.length > 0 && (
        <div className="mine-claims-rounds-list" aria-label="Claimable rounds">
          {claimItems.slice(0, compact ? 5 : 12).map((item) => {
            const rSol = item.solClaimed ? 0 : Number(item.solLamports) / 1e9;
            const rSat = Number(item.vestedSatAtoms) / 1e9;
            const rBtc = item.btcClaimed ? 0 : Number(item.btcAtoms) / 1e8;
            const canReclaimRent =
              item.solClaimed &&
              item.btcClaimed &&
              rSat <= 0 &&
              !item.nonceClosed &&
              Boolean(onCloseNonce);
            return (
              <div
                key={`${item.roundSlot}-${item.entryRow}`}
                className="mine-claims-round-row"
              >
                <div className="mine-claims-round-meta">
                  <strong>#{item.roundSlot}</strong>
                  <span
                    style={{
                      color: RANGE_TEXT[item.selection] ?? "var(--wt-muted)",
                      fontWeight: 700,
                    }}
                  >
                    {item.selectionCode || RANGE_LABELS[item.selection] || "C"}
                  </span>
                  <span className="mine-claims-round-vals">
                    {rSol > 0 && <span>{trimSol(rSol)} SOL</span>}
                    {rSat > 0 && (
                      <span>{formatCompactNum(rSat, 1)} WENSAT</span>
                    )}
                    {rBtc > 0 && <span>{formatBtcCompact(rBtc)} BTC</span>}
                  </span>
                </div>
                <div className="mine-row-actions">
                  {rSol > 0 && (
                    <button
                      type="button"
                      className="mine-chip"
                      disabled={busy || !selectedWalletId}
                      onClick={() => onClaimAsset("sol", item)}
                    >
                      SOL
                    </button>
                  )}
                  {rSat > 0 && (
                    <button
                      type="button"
                      className="mine-chip"
                      disabled={busy || !selectedWalletId}
                      onClick={() => onClaimAsset("sat", item)}
                    >
                      WENSAT
                    </button>
                  )}
                  {rBtc > 0 && (
                    <button
                      type="button"
                      className="mine-chip"
                      disabled={busy || !selectedWalletId}
                      onClick={() => onClaimAsset("btc", item)}
                    >
                      BTC
                    </button>
                  )}
                  {canReclaimRent && onCloseNonce && (
                    <button
                      type="button"
                      className="mine-chip"
                      disabled={busy}
                      onClick={() => onCloseNonce(item)}
                    >
                      Reclaim Rent
                    </button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}

      <div className="mine-claims-staking-row">
        <span>
          Staking · <strong>{formatBtcCompact(stakingBtcReady)} BTC</strong>
        </span>
        <button
          type="button"
          className="mine-claims-btc-btn"
          disabled={busy || !selectedWalletId || stakingBtcReady <= 0}
          onClick={onClaimStakingBtc}
        >
          Claim BTC
        </button>
      </div>
    </div>
  );
}

export function MineActiveSessionsStrip({
  sessions,
  busy,
  onStopSession,
  onOpenActive,
}: {
  sessions: SessionRecord[];
  busy: boolean;
  onStopSession: (id: string) => void;
  onOpenActive: () => void;
}) {
  const active = sessions.filter((s) => s.status !== "closed");
  if (active.length === 0) return null;
  const first = active[0];
  return (
    <div
      className="mine-floating-sessions"
      role="region"
      aria-label="Active mining sessions summary"
    >
      <div className="mine-floating-sessions-left">
        <i className="mine-icon-dot" aria-hidden="true" />
        <strong>
          {active.length} active {active.length === 1 ? "session" : "sessions"}
        </strong>
        <span>
          {first.strategyId} · {trimSol(first.depositSol ?? first.perRoundSol)}{" "}
          SOL ({trimSol(first.perRoundSol)}/r)
        </span>
      </div>
      <div className="mine-row-actions">
        {first.status === "active" && (
          <button
            type="button"
            className="icon-btn"
            aria-label={`Stop active session ${first.id}`}
            title="Stop session"
            disabled={busy}
            onClick={() => onStopSession(first.id)}
          >
            <Pause size={12} aria-hidden="true" />
          </button>
        )}
        <button type="button" className="mine-link-btn" onClick={onOpenActive}>
          Manage →
        </button>
      </div>
    </div>
  );
}

interface MineRecordsPanelProps {
  activeTab: RecordsTab;
  onTabChange: (tab: RecordsTab) => void;
  round?: RoundTelemetry;
  stats: ProtocolStats | null;
  staking: StakingOverviewResponse | null;
  sessions: SessionRecord[];
  portfolio: PortfolioResponse | null;
  protocolRounds: LeaderboardRound[];
  streak: StreakEntry[];
  userWeightsBps: number[];
  cluster: string;
  selectedWalletId: string;
  busy: boolean;
  inspectedRoundSlot?: number | null;
  onInspectMarketRound?: (round: FocusedMarketRound | null) => void;
  onDepositSession: (id: string, amountSol: number) => void;
  onStopSession: (id: string) => void;
  onCloseSession: (id: string) => void;
  onClaimAsset: (
    asset: "sol" | "sat" | "btc",
    item?: ClaimableRoundItem,
  ) => void;
  onClaimAll: () => void;
  onClaimStakingBtc: () => void;
  onCloseNonce?: (item: ClaimableRoundItem) => void;
  onLoadCurveFromSlot: (selection: number) => void;
  onNavigateSub: (sub: "assets" | "stake" | "portfolio") => void;
}

export function MineRecordsPanel({
  activeTab,
  onTabChange,
  round,
  stats,
  staking,
  sessions,
  portfolio,
  protocolRounds,
  streak,
  userWeightsBps,
  cluster,
  selectedWalletId,
  busy,
  inspectedRoundSlot = null,
  onInspectMarketRound,
  onDepositSession,
  onStopSession,
  onCloseSession,
  onClaimAsset,
  onClaimAll,
  onClaimStakingBtc,
  onCloseNonce,
  onLoadCurveFromSlot,
  onNavigateSub,
}: MineRecordsPanelProps) {
  const [lookupOpen, setLookupOpen] = useState(false);
  const [lookupInput, setLookupInput] = useState("");
  const [focusedSlot, setFocusedSlot] = useState<number | null>(null);
  const [showClosedSessions, setShowClosedSessions] = useState(false);
  const [depositSessionId, setDepositSessionId] = useState<string | null>(null);

  const currentSlot = round?.roundSlot ?? 0;
  const moveBps = round?.moveBps ?? 0;
  const innerBps = round?.innerBps ?? 5;
  const outerBps = round?.outerBps ?? 20;
  const liveRange =
    moveBps < -outerBps
      ? 0
      : moveBps < -innerBps
        ? 1
        : moveBps < innerBps
          ? 2
          : moveBps < outerBps
            ? 3
            : 4;

  const claimItems = portfolio?.claimItems ?? [];
  const history: EntryHistoryItem[] = portfolio?.history ?? [];

  const activeSessions = useMemo(
    () => sessions.filter((s) => s.status !== "closed"),
    [sessions],
  );
  const closedSessions = useMemo(
    () => sessions.filter((s) => s.status === "closed"),
    [sessions],
  );

  const activeRoundEntries = useMemo(() => {
    if (!currentSlot) return [];
    return history.filter(
      (h) =>
        h.roundSlot === currentSlot && h.kind.toLowerCase().includes("commit"),
    );
  }, [history, currentSlot]);

  const activeBadgeCount = activeRoundEntries.length + activeSessions.length;

  const pastRounds = useMemo(() => {
    const map = new Map<
      number,
      {
        roundSlot: number;
        selection: number;
        selectionCode: string;
        committedSol: number;
        solReturned: number;
        netSol: number;
        satVested: number;
        btcReady: number;
        hasUnclaimed: boolean;
        claimItem?: ClaimableRoundItem;
      }
    >();
    for (const c of claimItems) {
      const committed = c.stakedSol || 0;
      const returned = Number(c.solLamports) / 1e9;
      const hasUnclaimed =
        (!c.solClaimed && returned > 0) ||
        Number(c.vestedSatAtoms) > 0 ||
        (!c.btcClaimed && Number(c.btcAtoms) > 0);
      map.set(c.roundSlot, {
        roundSlot: c.roundSlot,
        selection: c.selection,
        selectionCode: c.selectionCode || RANGE_LABELS[c.selection] || "C",
        committedSol: committed,
        solReturned: returned,
        netSol: returned - committed,
        satVested: Number(c.vestedSatAtoms) / 1e9,
        btcReady: c.btcClaimed ? 0 : Number(c.btcAtoms) / 1e8,
        hasUnclaimed,
        claimItem: c,
      });
    }
    for (const h of history) {
      if (
        h.roundSlot > 0 &&
        h.roundSlot !== currentSlot &&
        !map.has(h.roundSlot)
      ) {
        const comm = h.amountSol ?? 0;
        map.set(h.roundSlot, {
          roundSlot: h.roundSlot,
          selection: h.selection ?? 2,
          selectionCode:
            typeof h.selection === "number"
              ? (RANGE_LABELS[h.selection] ?? "C")
              : "—",
          committedSol: comm,
          solReturned: 0,
          netSol: -comm,
          satVested: h.amountSat ?? 0,
          btcReady: h.amountBtc ?? 0,
          hasUnclaimed: false,
        });
      }
    }
    return Array.from(map.values()).sort((a, b) => b.roundSlot - a.roundSlot);
  }, [claimItems, history, currentSlot]);

  const latestWinBadge = useMemo(() => {
    const firstClaim = claimItems.find((c) => Number(c.vestedSatAtoms) > 0);
    if (firstClaim) {
      return {
        slot: firstClaim.roundSlot,
        sat: Number(firstClaim.vestedSatAtoms) / 1e9,
      };
    }
    const firstHist = history.find(
      (h) => h.roundSlot > 0 && (h.amountSat ?? 0) > 0,
    );
    if (firstHist) {
      return { slot: firstHist.roundSlot, sat: firstHist.amountSat ?? 0 };
    }
    const firstProto = protocolRounds[0];
    if (firstProto && firstProto.minerSat > 0) {
      return { slot: firstProto.roundSlot, sat: firstProto.minerSat };
    }
    return null;
  }, [claimItems, history, protocolRounds]);

  const firstPendingClaim = claimItems[0];
  const stakingBtcReady = staking?.claimableBtc ?? 0;
  const claimBadgeCount =
    claimItems.filter(
      (c) =>
        (!c.solClaimed && Number(c.solLamports) > 0) ||
        Number(c.vestedSatAtoms) > 0 ||
        (!c.btcClaimed && Number(c.btcAtoms) > 0),
    ).length + (stakingBtcReady > 0 ? 1 : 0);

  const visibleTapeRounds = protocolRounds.slice(0, 12);
  const tapeKpis = useMemo(() => {
    const list = visibleTapeRounds;
    const totalSol =
      stats?.volume24hSol ?? list.reduce((s, r) => s + (r.poolSol || 0), 0);
    const avgCrowdWin =
      list.length > 0
        ? list.reduce(
            (s, r) => s + (r.crowdShares?.[r.winningRange ?? 2] ?? 0.2) * 100,
            0,
          ) / list.length
        : 0;
    const paidBtc = (stats?.btcTreasurySat ?? 0) / 1e8;
    return { totalSol, avgCrowdWin, paidBtc };
  }, [visibleTapeRounds, stats]);

  const streakBySlot = useMemo(() => {
    const m = new Map<number, StreakEntry>();
    for (const s of streak) m.set(s.roundSlot, s);
    return m;
  }, [streak]);

  const solscanCluster = cluster === "mainnet-beta" ? "" : "?cluster=devnet";
  const viewedSlot = focusedSlot ?? currentSlot;

  const applyLookupSlot = (slotNum: number) => {
    if (!Number.isFinite(slotNum) || slotNum <= 0) return;
    setFocusedSlot(Math.floor(slotNum));
    setLookupOpen(false);
    onTabChange("claims");
  };

  // Determine live In range / Out of range status for active round entries
  const activeRangeStatus = useMemo(() => {
    if (activeRoundEntries.length === 0) return null;
    const knownSelections = activeRoundEntries
      .map((e) => e.selection)
      .filter((s): s is number => typeof s === "number" && s >= 0 && s <= 4);
    const inMoney =
      knownSelections.length > 0
        ? knownSelections.includes(liveRange)
        : (userWeightsBps[liveRange] ?? 0) > 0;
    return {
      inMoney,
      letter: RANGE_LABELS[liveRange] ?? "C",
      moveText: `${moveBps >= 0 ? "+" : ""}${(moveBps / 100).toFixed(2)}%`,
    };
  }, [activeRoundEntries, liveRange, userWeightsBps, moveBps]);

  const displayedSessions = showClosedSessions ? sessions : activeSessions;

  return (
    <section
      className="wt-wpanel mine-records-panel"
      aria-label="Round details"
    >
      <header className="mine-round-topbar">
        <div
          className="wt-tabs-underline mine-round-tabs"
          role="tablist"
          aria-label="Mining records and claims"
        >
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "active"}
            onClick={() => onTabChange("active")}
          >
            <span>Active</span>
            {activeBadgeCount > 0 && (
              <em className="mine-tab-badge">{activeBadgeCount}</em>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "rounds"}
            onClick={() => onTabChange("rounds")}
          >
            <span>Rounds</span>
            {pastRounds.length > 0 && (
              <em className="mine-tab-badge">{pastRounds.length}</em>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "claims"}
            onClick={() => onTabChange("claims")}
          >
            <span>Claims</span>
            {claimBadgeCount > 0 && (
              <em className="mine-tab-badge is-alert">{claimBadgeCount}</em>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "activity"}
            onClick={() => onTabChange("activity")}
          >
            <span>Activity</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "market"}
            onClick={() => onTabChange("market")}
          >
            <span>Market</span>
          </button>
        </div>

        <div className="mine-round-head-tools">
          {latestWinBadge && (
            <button
              type="button"
              className="mine-round-win-pill"
              title={`Inspect Round #${latestWinBadge.slot}`}
              onClick={() => {
                setFocusedSlot(latestWinBadge.slot);
                onTabChange("claims");
              }}
            >
              #{latestWinBadge.slot} · +
              {formatCompactNum(latestWinBadge.sat, 1)} WENSAT
            </button>
          )}
          {focusedSlot !== null && focusedSlot !== currentSlot && (
            <button
              type="button"
              className="mine-live-return-pill"
              onClick={() => setFocusedSlot(null)}
            >
              Live →
            </button>
          )}
          <span className="mine-round-slot-pill">
            Round {currentSlot > 0 ? currentSlot : "—"}
          </span>
          <button
            type="button"
            className="icon-btn"
            aria-label="Lookup round"
            title="Lookup round"
            onClick={() => {
              setLookupInput(String(viewedSlot || currentSlot || ""));
              setLookupOpen(true);
            }}
          >
            <Search size={13} aria-hidden="true" />
          </button>
        </div>
      </header>

      {activeTab === "active" && (
        <div className="mine-active-dock">
          {activeRangeStatus && (
            <div
              className={`mine-active-live-status ${activeRangeStatus.inMoney ? "is-winning" : "is-losing"}`}
              role="status"
            >
              <i className="mine-active-live-dot" aria-hidden="true" />
              <span>
                {activeRangeStatus.inMoney ? "In range" : "Out of range"} ·{" "}
                {activeRangeStatus.letter} ({activeRangeStatus.moveText})
              </span>
            </div>
          )}

          {activeRoundEntries.length > 0 && (
            <div className="mine-table-scroll">
              <table className="mine-table" aria-label="Active round entries">
                <thead>
                  <tr>
                    <th>Range</th>
                    <th>Committed</th>
                    <th>Stage</th>
                    <th>Status</th>
                    <th>Tx</th>
                  </tr>
                </thead>
                <tbody>
                  {activeRoundEntries.map((entry) => {
                    const sel =
                      typeof entry.selection === "number"
                        ? RANGE_LABELS[entry.selection]
                        : "—";
                    return (
                      <tr key={entry.id}>
                        <td>
                          <strong
                            style={{
                              color:
                                typeof entry.selection === "number"
                                  ? RANGE_TEXT[entry.selection]
                                  : "var(--wt-text)",
                            }}
                          >
                            {sel}
                          </strong>
                        </td>
                        <td>{trimSol(entry.amountSol ?? 0)} SOL</td>
                        <td>{entry.kind}</td>
                        <td>{entry.status}</td>
                        <td className="f-mono">
                          {entry.txSignature ? (
                            <a
                              href={`https://solscan.io/tx/${encodeURIComponent(entry.txSignature)}${solscanCluster}`}
                              target="_blank"
                              rel="noreferrer"
                            >
                              {shortSig(entry.txSignature)}
                            </a>
                          ) : (
                            "—"
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {sessions.length > 0 && (
            <div className="mine-sessions-compact">
              <div className="mine-sessions-compact-head">
                <span>Active Sessions ({activeSessions.length})</span>
                {closedSessions.length > 0 && (
                  <button
                    type="button"
                    className="mine-link-btn"
                    onClick={() => setShowClosedSessions((v) => !v)}
                  >
                    {showClosedSessions
                      ? "Hide closed"
                      : `Closed (${closedSessions.length})`}
                  </button>
                )}
              </div>

              {displayedSessions.length > 0 && (
                <div className="mine-table-scroll">
                  <table className="mine-table" aria-label="Mining sessions">
                    <thead>
                      <tr>
                        <th>Strategy</th>
                        <th>Schedule</th>
                        <th>Balance</th>
                        <th>Status</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {displayedSessions.map((sess) => {
                        const isDepositing = depositSessionId === sess.id;
                        return (
                          <tr key={sess.id}>
                            <td>{sess.strategyId}</td>
                            <td>
                              {sess.scheduleMode ?? "every"} ·{" "}
                              {sess.roundsCount ??
                                Math.max(1, sess.roundsPlayed)}
                              r
                            </td>
                            <td>
                              {trimSol(sess.depositSol ?? sess.perRoundSol)} SOL{" "}
                              <span className="mine-muted-note">
                                ({trimSol(sess.perRoundSol)}/r)
                              </span>
                            </td>
                            <td>{sess.status}</td>
                            <td className="mine-row-actions">
                              {sess.status === "active" &&
                                (isDepositing ? (
                                  <span className="mine-deposit-inline">
                                    {[0.05, 0.1, 0.25].map((amt) => (
                                      <button
                                        key={amt}
                                        type="button"
                                        className="mine-chip"
                                        disabled={busy}
                                        onClick={() => {
                                          onDepositSession(sess.id, amt);
                                          setDepositSessionId(null);
                                        }}
                                      >
                                        +{amt}
                                      </button>
                                    ))}
                                    <button
                                      type="button"
                                      className="mine-chip"
                                      onClick={() => setDepositSessionId(null)}
                                    >
                                      ×
                                    </button>
                                  </span>
                                ) : (
                                  <>
                                    <button
                                      type="button"
                                      className="icon-btn"
                                      aria-label={`Deposit session ${sess.id}`}
                                      title="Top up session"
                                      disabled={busy}
                                      onClick={() =>
                                        setDepositSessionId(sess.id)
                                      }
                                    >
                                      <Plus size={13} aria-hidden="true" />
                                    </button>
                                    <button
                                      type="button"
                                      className="icon-btn"
                                      aria-label={`Stop session ${sess.id}`}
                                      title="Stop session"
                                      disabled={busy}
                                      onClick={() => onStopSession(sess.id)}
                                    >
                                      <Pause size={13} aria-hidden="true" />
                                    </button>
                                  </>
                                ))}
                              {sess.status !== "closed" && (
                                <button
                                  type="button"
                                  className="icon-btn"
                                  aria-label={`Close session ${sess.id}`}
                                  title="Close session"
                                  disabled={busy}
                                  onClick={() => onCloseSession(sess.id)}
                                >
                                  <Trash2 size={13} aria-hidden="true" />
                                </button>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}

          {activeRoundEntries.length === 0 && activeSessions.length === 0 && (
            <div className="mine-empty-row">
              <span>
                No active entries in Round #
                {currentSlot > 0 ? currentSlot : "—"} yet.
              </span>
              {firstPendingClaim ? (
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={() => {
                    setFocusedSlot(firstPendingClaim.roundSlot);
                    onTabChange("claims");
                  }}
                >
                  Claim #{firstPendingClaim.roundSlot} →
                </button>
              ) : pastRounds.length > 0 ? (
                <button
                  type="button"
                  className="mine-link-btn"
                  onClick={() => onTabChange("rounds")}
                >
                  Last #{pastRounds[0].roundSlot} →
                </button>
              ) : null}
            </div>
          )}
        </div>
      )}

      {activeTab === "rounds" && (
        <div className="mine-table-scroll">
          <table className="mine-table" aria-label="Past rounds">
            <thead>
              <tr>
                <th>Round</th>
                <th>Committed</th>
                <th>Net</th>
                <th>Earned</th>
                <th>Yield</th>
                <th>Action</th>
              </tr>
            </thead>
            <tbody>
              {pastRounds.length === 0 ? (
                <tr>
                  <td colSpan={6} className="mine-muted-note">
                    No settled rounds for this wallet yet.
                  </td>
                </tr>
              ) : (
                pastRounds.map((pr) => {
                  const netCls =
                    pr.netSol > 0.00001
                      ? "mine-pnl-pos"
                      : pr.netSol < -0.00001
                        ? "mine-pnl-neg"
                        : "mine-pnl-flat";
                  const netText =
                    Math.abs(pr.netSol) < 0.00001
                      ? "0"
                      : `${pr.netSol > 0 ? "+" : "−"}${trimSol(Math.abs(pr.netSol))} SOL`;
                  return (
                    <tr key={pr.roundSlot}>
                      <td>
                        #{pr.roundSlot}{" "}
                        <strong
                          style={{
                            color:
                              RANGE_TEXT[pr.selection] ?? "var(--wt-muted)",
                          }}
                        >
                          {pr.selectionCode}
                        </strong>
                      </td>
                      <td>{trimSol(pr.committedSol)} SOL</td>
                      <td className={netCls}>{netText}</td>
                      <td>{formatCompactNum(pr.satVested, 1)} WENSAT</td>
                      <td>
                        {pr.btcReady > 0
                          ? `${formatBtcCompact(pr.btcReady)} BTC`
                          : "—"}
                      </td>
                      <td className="mine-row-actions">
                        <button
                          type="button"
                          className="mine-link-btn"
                          onClick={() => {
                            setFocusedSlot(pr.roundSlot);
                            onTabChange("claims");
                          }}
                        >
                          {pr.hasUnclaimed ? "Claim" : "Open"}
                        </button>
                        <button
                          type="button"
                          className="icon-btn"
                          title={`Load #${pr.roundSlot} (${RANGE_NAMES[pr.selection] ?? "Center"}) into Mine`}
                          aria-label={`Load curve from round ${pr.roundSlot}`}
                          onClick={() => onLoadCurveFromSlot(pr.selection)}
                        >
                          <RotateCcw size={12} aria-hidden="true" />
                        </button>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      )}

      {activeTab === "claims" && (
        <MineClaimsPanel
          portfolio={portfolio}
          staking={staking}
          currentSlot={currentSlot}
          focusedSlot={focusedSlot}
          selectedWalletId={selectedWalletId}
          busy={busy}
          onClaimAsset={onClaimAsset}
          onClaimAll={onClaimAll}
          onClaimStakingBtc={onClaimStakingBtc}
          onCloseNonce={onCloseNonce}
          onSelectRound={setFocusedSlot}
          onOpenLookup={() => {
            setLookupInput(String(viewedSlot || currentSlot || ""));
            setLookupOpen(true);
          }}
        />
      )}

      {activeTab === "activity" && (
        <div className="mine-table-scroll">
          <table className="mine-table" aria-label="Mining activity log">
            <thead>
              <tr>
                <th>Time</th>
                <th>Action</th>
                <th>Round</th>
                <th>Amount</th>
                <th>Status</th>
                <th>Tx</th>
              </tr>
            </thead>
            <tbody>
              {history.length === 0 ? (
                <tr>
                  <td colSpan={6} className="mine-muted-note">
                    No mining transactions recorded yet.
                  </td>
                </tr>
              ) : (
                history.slice(0, 16).map((h) => (
                  <tr key={h.id}>
                    <td>{formatHmSec(h.createdAt)}</td>
                    <td>{h.kind}</td>
                    <td>{h.roundSlot > 0 ? `#${h.roundSlot}` : "—"}</td>
                    <td>
                      {h.amountSol
                        ? `${trimSol(h.amountSol)} SOL`
                        : h.amountSat
                          ? `${formatCompactNum(h.amountSat, 1)} WENSAT`
                          : h.amountBtc
                            ? `${formatBtcCompact(h.amountBtc)} BTC`
                            : "—"}
                    </td>
                    <td>{h.status}</td>
                    <td className="f-mono">
                      {h.txSignature ? (
                        <a
                          href={`https://solscan.io/tx/${encodeURIComponent(h.txSignature)}${solscanCluster}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          {shortSig(h.txSignature)}{" "}
                          <ExternalLink size={11} aria-hidden="true" />
                        </a>
                      ) : (
                        "—"
                      )}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}

      {activeTab === "market" && (
        <div className="mine-proto-wrap">
          <div className="mine-tape-head">
            <div className="mine-tape-summary">
              <span>
                24h <b>{formatCompactNum(tapeKpis.totalSol, 1)} SOL</b>
              </span>
              <span>·</span>
              <span>
                Win <b>{tapeKpis.avgCrowdWin.toFixed(0)}%</b>
              </span>
              <span>·</span>
              <span>
                BTC <b>{formatBtcCompact(tapeKpis.paidBtc)}</b>
              </span>
            </div>
            <button
              type="button"
              className="mine-link-btn"
              onClick={() => onNavigateSub("assets")}
            >
              Full Assets →
            </button>
          </div>

          <div className="mine-table-scroll">
            <table
              className="mine-table"
              aria-label="Market tape settled rounds"
            >
              <thead>
                <tr>
                  <th>Round</th>
                  <th>Time</th>
                  <th>Win</th>
                  <th>Move</th>
                  <th>Pool SOL</th>
                  <th>Miners</th>
                  <th>WENSAT</th>
                </tr>
              </thead>
              <tbody>
                {visibleTapeRounds.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="mine-muted-note">
                      No settled rounds indexed yet.
                    </td>
                  </tr>
                ) : (
                  visibleTapeRounds.map((r) => {
                    const isSelected = inspectedRoundSlot === r.roundSlot;
                    const streakMatch = streakBySlot.get(r.roundSlot);
                    const winIdx = r.winningRange ?? 2;
                    return (
                      <tr
                        key={r.roundSlot}
                        className={`mine-tape-row${isSelected ? " is-selected" : ""}`}
                        title="Click to inspect this round on the BTC chart"
                        onClick={() => {
                          if (!onInspectMarketRound) return;
                          if (isSelected) {
                            onInspectMarketRound(null);
                            return;
                          }
                          onInspectMarketRound({
                            roundSlot: r.roundSlot,
                            openPriceUsd: streakMatch?.openPriceUsd,
                            closePriceUsd: streakMatch?.closePriceUsd,
                            moveBps: r.moveBps,
                            winningRange: winIdx,
                            code: r.code || RANGE_LABELS[winIdx] || "C",
                            settledAt: r.settledAt || streakMatch?.settledAt,
                          });
                        }}
                      >
                        <td>#{r.roundSlot}</td>
                        <td>{formatHmSec(r.settledAt)}</td>
                        <td>
                          <strong
                            style={{
                              color: RANGE_TEXT[winIdx] ?? "var(--wt-muted)",
                            }}
                          >
                            {r.code || RANGE_LABELS[winIdx]}
                          </strong>
                        </td>
                        <td>
                          {r.moveBps >= 0 ? "+" : ""}
                          {(r.moveBps / 100).toFixed(2)}%
                        </td>
                        <td>{trimSol(r.poolSol)}</td>
                        <td>{r.minerCount}</td>
                        <td>{formatCompactNum(r.minerSat, 1)}</td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {lookupOpen && (
        <Dialog title="Round Lookup" onClose={() => setLookupOpen(false)}>
          <div className="mine-modal-form">
            <div className="mine-field">
              <label htmlFor="mine-lookup-slot">Round Number</label>
              <input
                id="mine-lookup-slot"
                className="mine-modal-input"
                inputMode="numeric"
                placeholder="e.g. 145"
                value={lookupInput}
                onChange={(e) => setLookupInput(e.target.value)}
              />
            </div>

            {pastRounds.length > 0 && (
              <div className="mine-field">
                <label>Recent Rounds</label>
                <div className="mine-quick-chips">
                  {pastRounds.slice(0, 10).map((pr) => (
                    <button
                      key={pr.roundSlot}
                      type="button"
                      className="mine-chip"
                      onClick={() => applyLookupSlot(pr.roundSlot)}
                    >
                      #{pr.roundSlot}
                      {pr.hasUnclaimed ? " ★" : ""}
                    </button>
                  ))}
                </div>
              </div>
            )}

            <div className="mine-modal-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => {
                  setFocusedSlot(null);
                  setLookupOpen(false);
                }}
              >
                Live Round
              </button>
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={() => applyLookupSlot(Number(lookupInput))}
              >
                Inspect Round
              </button>
            </div>
          </div>
        </Dialog>
      )}
    </section>
  );
}
