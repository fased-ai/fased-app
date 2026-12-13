import { Suspense, useMemo, useState } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import type {
  LeaderboardRound,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  SessionRecord,
} from "../../wen-mining";
import { aggregatePastRounds } from "./MineRecordsPanel";
import {
  loadRoundNotes,
  saveRoundNote,
  type JournalRoundInput,
  type JournalSessionInput,
} from "./mine-journal-analytics";

const MineTradingJournal = lazyWithRetry(() =>
  import("./MineTradingJournal").then((m) => ({
    default: m.MineTradingJournal,
  })),
);

export interface MineJournalPaneProps {
  selectedWalletId: string;
  walletOwner?: string | null;
  portfolio: PortfolioResponse | null;
  round?: RoundTelemetry;
  stats: ProtocolStats | null;
  protocolRounds: readonly LeaderboardRound[];
  sessions: readonly SessionRecord[];
  syncingArchive?: boolean;
  onSyncArchive?: () => void;
  onPersistJournalNote?: (slot: number, note: string, tags?: string[]) => void;
  onOpenRound?: (slot: number) => void;
}

export function MineJournalPane({
  selectedWalletId,
  walletOwner,
  portfolio,
  round,
  stats,
  protocolRounds,
  sessions,
  syncingArchive = false,
  onSyncArchive,
  onPersistJournalNote,
  onOpenRound,
}: MineJournalPaneProps) {
  const [localNotes, setLocalNotes] = useState<Record<string, string>>(() =>
    loadRoundNotes(walletOwner ?? selectedWalletId),
  );

  const { mergedNotes, mergedTags } = useMemo(() => {
    const outNotes: Record<string, string> = { ...localNotes };
    const outTags: Record<string, string[]> = {};
    if (portfolio?.journalNotes) {
      for (const [k, rec] of Object.entries(portfolio.journalNotes)) {
        if (rec.note) outNotes[k] = rec.note;
        if (Array.isArray(rec.tags) && rec.tags.length > 0) {
          outTags[k] = rec.tags;
        }
      }
    }
    return { mergedNotes: outNotes, mergedTags: outTags };
  }, [localNotes, portfolio?.journalNotes]);

  const protoRoundBySlot = useMemo(() => {
    const map = new Map<string, LeaderboardRound>();
    for (const r of protocolRounds) {
      if (r && Number.isFinite(r.roundSlot)) {
        map.set(String(r.roundSlot), r);
      }
    }
    return map;
  }, [protocolRounds]);

  const pastRounds = useMemo(
    () =>
      aggregatePastRounds(
        portfolio?.claimItems ?? [],
        portfolio?.history ?? [],
        round?.roundSlot ?? 0,
      ),
    [portfolio?.claimItems, portfolio?.history, round?.roundSlot],
  );

  const journalRounds = useMemo<JournalRoundInput[]>(
    () =>
      pastRounds.map((r) => {
        const pr = protoRoundBySlot.get(String(r.roundSlot));
        const itemWin = r.items.find(
          (it) => typeof it.winningRange === "number",
        )?.winningRange;
        const exactStakeSol =
          r.exactStakeLamports != null
            ? Number(r.exactStakeLamports) / 1e9
            : r.items.reduce(
                (sum, it) => sum + (it.exact ? Number(it.stakedSol || 0) : 0),
                0,
              );
        return {
          roundSlot: r.roundSlot,
          committedSol: Number(r.committedLamports) / 1e9,
          returnedSol: Number(r.solReturnLamports) / 1e9,
          exactStakeSol,
          satAwarded: Number(r.satAwardedAtoms) / 1e9,
          btcAwarded: Number(r.btcAcquiredAtoms) / 1e8,
          curveWeightsBps: r.curveWeights,
          startSec: pr?.start ?? (pr?.settledAt ? pr.settledAt - 600 : null),
          winningRange: pr?.winningRange ?? itemWin ?? null,
          innerBps: pr?.innerBps ?? null,
          outerBps: pr?.outerBps ?? null,
        };
      }),
    [pastRounds, protoRoundBySlot],
  );

  const journalSessions = useMemo<JournalSessionInput[]>(
    () =>
      sessions.map((s) => {
        const curveBps =
          Array.isArray(s.curve) && s.curve.length === 80
            ? [0, 1, 2, 3, 4].map((bi) => {
                let sum = 0;
                for (let k = bi * 16; k < (bi + 1) * 16; k++) {
                  sum += s.curve[k] ?? 0;
                }
                return Math.round(sum * 10_000);
              })
            : null;
        return {
          id: s.id,
          name: s.strategyId || s.id,
          status: s.status,
          roundsPlayed: s.roundsPlayed ?? 0,
          roundsCount: s.roundsCount ?? 0,
          committedSol: s.totalCommittedSol ?? s.depositSol ?? 0,
          returnedSol: s.totalClaimedSol ?? 0,
          curveWeightsBps: curveBps,
        };
      }),
    [sessions],
  );

  if (!selectedWalletId) {
    return (
      <div className="mine-round-journal-wrap">
        <p className="wrx-muted-line">
          Select a wallet to view your trading journal.
        </p>
      </div>
    );
  }

  return (
    <div className="mine-round-journal-wrap">
      <Suspense fallback={<p className="wrx-muted-line">Loading…</p>}>
        <MineTradingJournal
          rounds={journalRounds}
          epochSec={stats?.epoch ?? null}
          sessions={journalSessions}
          notes={mergedNotes}
          tagsBySlot={mergedTags}
          onSaveNote={(slotStr, note, tags) => {
            const next = saveRoundNote(
              walletOwner ?? selectedWalletId,
              slotStr,
              note,
            );
            setLocalNotes(next);
            const slotNum = Number(slotStr);
            if (Number.isFinite(slotNum) && slotNum > 0) {
              onPersistJournalNote?.(slotNum, note, tags);
            }
          }}
          onSyncArchive={onSyncArchive}
          syncingArchive={syncingArchive}
          onOpenRound={onOpenRound}
        />
      </Suspense>
    </div>
  );
}
