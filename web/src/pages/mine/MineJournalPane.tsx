import { MineAccounting } from "./MineAccounting";
import { Suspense, useMemo, useState } from "react";
import { lazyWithRetry } from "../../lib/chunk-recovery";
import type {
  LeaderboardRound,
  PortfolioResponse,
  ProtocolStats,
  RoundTelemetry,
  SessionRecord,
} from "../../wen-mining";
import { walletRoundHistory } from "./mine-round-history";
import {
  loadRoundNotes,
  saveRoundNote,
  journalMetadata,
  journalRoundInputs,
  journalSessionInputs,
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
  onWalletOverview?: () => void;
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
  onWalletOverview,
  onSyncArchive,
  onPersistJournalNote,
  onOpenRound,
}: MineJournalPaneProps) {
  const [localNotes, setLocalNotes] = useState<Record<string, string>>(() =>
    loadRoundNotes(walletOwner || selectedWalletId),
  );

  const { mergedNotes, mergedTags } = useMemo(() => {
    const outNotes: Record<string, string> = { ...localNotes };
    const outTags: Record<string, string[]> = {};
    if (portfolio?.journalNotes) {
      for (const [k, rec] of Object.entries(portfolio.journalNotes)) {
        if (rec.note) outNotes[k] = rec.note;
        else delete outNotes[k];
        if (Array.isArray(rec.tags) && rec.tags.length > 0) {
          outTags[k] = rec.tags;
        }
      }
    }
    return { mergedNotes: outNotes, mergedTags: outTags };
  }, [localNotes, portfolio?.journalNotes]);

  const protoRoundBySlot = useMemo(
    () => journalMetadata(protocolRounds, portfolio?.archivedRounds),
    [protocolRounds, portfolio?.archivedRounds],
  );

  const pastRounds = useMemo(
    () =>
      walletRoundHistory(portfolio, round?.roundSlot ?? 0, protoRoundBySlot),
    [portfolio, round?.roundSlot, protoRoundBySlot],
  );

  const journalRounds = useMemo(
    () => journalRoundInputs(pastRounds, protoRoundBySlot),
    [pastRounds, protoRoundBySlot],
  );
  const journalSessions = useMemo(
    () => journalSessionInputs(sessions),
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
        <MineAccounting portfolio={portfolio} walletId={selectedWalletId} />
        <MineTradingJournal
          onWalletOverview={onWalletOverview}
          rounds={journalRounds}
          epochSec={stats?.epoch ?? null}
          sessions={journalSessions}
          notes={mergedNotes}
          tagsBySlot={mergedTags}
          onSaveNote={(slotStr, note, tags) => {
            const next = saveRoundNote(
              walletOwner || selectedWalletId,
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
