import type { ArchivedWalletRound } from "../../wen-mining";
import type { ComposerTab } from "./MineComposer";
import type { RecordsTab } from "./MineRecordsPanel";
import type { ClusterChoice } from "./mine-network";
import { parseSharedCurveParam } from "./mine-budget";
export function extractTxSignature(res: unknown): string | undefined {
  if (!res || typeof res !== "object") return undefined;
  const r = res as Record<string, unknown>;
  const ledger =
    r.ledger && typeof r.ledger === "object"
      ? (r.ledger as Record<string, unknown>)
      : null;
  const sig =
    (typeof ledger?.txSignature === "string" && ledger.txSignature) ||
    (typeof ledger?.signature === "string" && ledger.signature) ||
    (typeof r.txSignature === "string" && r.txSignature) ||
    (typeof r.signature === "string" && r.signature) ||
    "";
  return sig.trim() || undefined;
}

export function commitReceipt(ledger: unknown, slot: number) {
  const confirmed =
    typeof ledger === "object" &&
    ledger !== null &&
    "state" in ledger &&
    ledger.state === "confirmed";
  const round = slot > 0 ? `Round #${slot}` : "round";
  if (!confirmed)
    return {
      status: "pending",
      title: `Submitted ${round} · Pending`,
    } as const;
  return {
    status: "ok",
    title: slot > 0 ? `Entered ${round}` : "Round entered",
  } as const;
}

export function classifyReceiptErrorStatus(msg: string): "warn" | "error" {
  const low = msg.toLowerCase();
  if (
    low.includes("not included") ||
    low.includes("expired") ||
    low.includes("timed out") ||
    low.includes("timeout") ||
    low.includes("quote_unknown") ||
    low.includes("recovery_window_exceeded") ||
    low.includes("recovery window") ||
    low.includes("no claimable btc")
  ) {
    return "warn";
  }
  return "error";
}

export function formatMineActionError(raw: string): string {
  const msg = String(raw || "").trim();
  if (/QUOTE_UNKNOWN|Unknown quote/i.test(msg)) {
    return "Quote expired — click again to refresh.";
  }
  if (
    /RECOVERY_WINDOW_EXCEEDED|History outside bounded recovery window/i.test(
      msg,
    )
  ) {
    return "Saved action is past the recovery window — refresh and try Recover again.";
  }
  if (/No claimable BTC/i.test(msg)) {
    return "BTC payout already settled — refreshed.";
  }
  return msg;
}

export function draftKey(cluster: ClusterChoice) {
  return cluster === "devnet"
    ? "fased:mine:draft-v1"
    : "fased:mine:draft-v1:mainnet-beta";
}
export const UI_STORAGE_KEY = "fased:mine:ui-v1";
export const REVEAL_ALERT_KEY = "fased:mine:reveal-alert-v1";

export function formatRevealTime(unixSec?: number): string {
  if (!unixSec || unixSec <= 0) return "";
  const d = new Date(unixSec * 1000);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

export function shortAddr(addr: string): string {
  if (!addr || addr.length <= 10) return addr;
  return `${addr.slice(0, 4)}…${addr.slice(-4)}`;
}

export function parseSharedCurveFromHash(): number[] | null {
  try {
    const hash = window.location.hash || "";
    const qIdx = hash.indexOf("?");
    if (qIdx < 0) return null;
    const raw = new URLSearchParams(hash.slice(qIdx + 1)).get("curve");
    return parseSharedCurveParam(raw);
  } catch {
    return null;
  }
}

export function loadStoredDraft(cluster: ClusterChoice): {
  weightsBps?: number[];
  amountStr?: string;
  roundsCount?: number;
} {
  try {
    const raw =
      typeof localStorage !== "undefined"
        ? localStorage.getItem(draftKey(cluster))
        : null;
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

export function loadStoredUi(): {
  composerTab?: ComposerTab;
  recordsTab?: RecordsTab;
  mobileView?: "mine" | "chart" | "activity";
} {
  try {
    const raw =
      typeof localStorage !== "undefined"
        ? localStorage.getItem(UI_STORAGE_KEY)
        : null;
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object") return {};
    const out = { ...parsed } as {
      composerTab?: ComposerTab;
      recordsTab?: RecordsTab | string;
      mobileView?: "mine" | "chart" | "activity";
    };
    if (out.recordsTab === "claims") {
      out.recordsTab = "active";
    }
    return out as {
      composerTab?: ComposerTab;
      recordsTab?: RecordsTab;
      mobileView?: "mine" | "chart" | "activity";
    };
  } catch {
    return {};
  }
}

export function formatRangeBoundLabels(
  innerBps = 5,
  outerBps = 20,
): readonly string[] {
  const inner = (innerBps / 100).toFixed(2);
  const outer = (outerBps / 100).toFixed(2);
  return [
    `< −${outer}%`,
    `−${outer}% to −${inner}%`,
    `−${inner}% to +${inner}%`,
    `+${inner}% to +${outer}%`,
    `≥ +${outer}%`,
  ];
}

export function humanizeExecMode(mode: string): string {
  if (mode === "standalone") return "Standalone";
  if (mode === "hybrid") return "Hybrid";
  if (mode === "ai") return "AI Strategist";
  return mode;
}

export function humanizeScheduleKind(kind: string): string {
  if (kind === "interval") return "Interval";
  if (kind === "continuous") return "Continuous";
  if (kind === "event") return "Round event";
  return kind;
}

// First visible settled row in this document. This is a viewport observation,
// not the time the upstream provider published a payment. Keep diagnostics
// in the local Performance timeline, without wallet identifiers or amounts.
const seenReceipts = new Set<string>();
export function receiptVisibility(
  archive: ArchivedWalletRound | undefined,
  surface: "rounds" | "portfolio" | "detail",
  walletId?: string,
) {
  const timing = archive?.receiptTiming;
  if (
    !timing ||
    !archive?.fallbackPaidLamports ||
    archive.fallbackPaidLamports === "0" ||
    typeof IntersectionObserver === "undefined" ||
    typeof performance.mark !== "function"
  )
    return;
  const { observedAtMs, writeAtMs } = timing;
  if (
    !Number.isSafeInteger(observedAtMs) ||
    !Number.isSafeInteger(writeAtMs) ||
    observedAtMs < performance.timeOrigin ||
    writeAtMs < observedAtMs ||
    writeAtMs > Date.now() ||
    Date.now() - writeAtMs > 600000
  )
    return;
  const key = [
    walletId,
    archive.roundSlot,
    observedAtMs,
    writeAtMs,
    surface,
  ].join("/");
  if (seenReceipts.has(key)) return;
  return (node: HTMLElement | null) => {
    if (!node) return;
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry?.isIntersecting || !node.isConnected || document.hidden)
        return;
      observer.disconnect();
      const visibleAtMs = Math.round(performance.timeOrigin + entry.time);
      if (
        visibleAtMs < writeAtMs ||
        visibleAtMs - writeAtMs > 600000 ||
        seenReceipts.has(key)
      )
        return;
      const name = "fased.mine.receipt.visible";
      if (seenReceipts.size >= 128) {
        seenReceipts.clear();
        performance.clearMarks(name);
      }
      seenReceipts.add(key);
      performance.mark(name, {
        startTime: entry.time,
        detail: {
          round: archive.roundSlot,
          surface,
          observedAtMs,
          writeAtMs,
          visibleAtMs,
          observationToWriteMs: writeAtMs - observedAtMs,
          writeToVisibleMs: visibleAtMs - writeAtMs,
        },
      });
    });
    observer.observe(node);
    return () => {
      observer.takeRecords();
      observer.disconnect();
    };
  };
}
