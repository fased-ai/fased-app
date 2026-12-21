import { useLiveMargin } from "./useLiveMargin";
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  ArrowUpRight,
  BarChart3,
  Calendar,
  Camera,
  CandlestickChart,
  Check,
  Clock3,
  Download,
  Pencil,
  Plus,
  RefreshCw,
  Tag,
  Trash2,
  TrendingUp,
  Upload,
  X,
} from "../../icons";
import {
  annotateDeskJournal,
  createDeskJournalEntry,
  deleteDeskJournalEntry,
  importDeskJournalCSV,
  listDeskIdeas,
  listDeskJournal,
  listDeskLessons,
  syncDeskJournal,
  type IdeaRecord,
  type JournalEntry,
  type LessonRecord,
} from "../../quantlab-desk";
import { venueDisplayName } from "../../market-data";
import { Dialog } from "../shared";
import { MarketAssetIcon } from "../shared/MarketAssetIcon";
import { JournalIdeasSection } from "./JournalIdeasSection";
import {
  buildEquityDrawdownSvg,
  buildMonthCalendar,
  classifyJournalEntryMode,
  journalModes,
  computeTradeJournalAnalytics,
  downloadJournalCsv,
  downloadJournalCsvTemplate,
  formatJournalPrice,
  formatJournalR,
  normalizeJournalEntryOutcome,
  type JournalAttributionDimension,
  type JournalScopeMode,
  type UnifiedOpenPosition,
} from "./trade-journal-analytics";

const MAX_SCREENSHOT_BYTES = 256 * 1024;
const MAX_SCREENSHOTS_TOTAL_BYTES = 800 * 1024;
const SOLANA_MINT_RE = /^[1-9A-HJ-NP-Za-km-z]{32,48}$/;

function isLikelySolanaMint(sym: string): boolean {
  const clean = sym.trim();
  return SOLANA_MINT_RE.test(clean) && /[a-z]/.test(clean);
}

function normalizeReplayVenue(venue: string, symbol: string): string {
  const clean = (venue || "").trim().toLowerCase();
  if (clean && clean !== "paper" && clean !== "csv" && clean !== "manual") {
    return clean;
  }
  return isLikelySolanaMint(symbol) ? "solana" : "hyperliquid";
}

function utf8ByteLength(str: string): number {
  return new TextEncoder().encode(str).length;
}

function fmtUsdSigned(value: number): string {
  const abs = Math.abs(value);
  const formatted = abs >= 1000 ? abs.toFixed(0) : abs.toFixed(2);
  if (value > 0.0001) return `+$${formatted}`;
  if (value < -0.0001) return `-$${formatted}`;
  return "$0.00";
}

function fmtUsdAbs(value: number): string {
  const abs = Math.abs(value);
  return `$${abs >= 1000 ? abs.toFixed(0) : abs.toFixed(2)}`;
}

function fmtCompactCellUsd(value: number): string {
  const abs = Math.abs(value);
  const num =
    abs >= 1000
      ? `${(abs / 1000).toFixed(1)}k`
      : abs >= 100
        ? abs.toFixed(0)
        : abs.toFixed(1);
  if (value > 0.0001) return `+$${num}`;
  if (value < -0.0001) return `-$${num}`;
  return "$0";
}

function fmtShortDate(tsMs: number): string {
  if (!tsMs) return "—";
  const d = new Date(tsMs);
  return `${String(d.getUTCMonth() + 1).padStart(2, "0")}/${String(d.getUTCDate()).padStart(2, "0")} ${String(d.getUTCHours()).padStart(2, "0")}:${String(d.getUTCMinutes()).padStart(2, "0")}`;
}

async function resizeImageFileToDataUrl(file: Blob): Promise<string> {
  const url = URL.createObjectURL(file);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error("Failed to load image"));
      el.src = url;
    });
    const widths = [1200, 900, 640];
    const qualities = [0.82, 0.65, 0.48, 0.35];
    let best = "";
    for (const maxW of widths) {
      const scale = img.width > maxW ? maxW / img.width : 1;
      const w = Math.max(1, Math.round(img.width * scale));
      const h = Math.max(1, Math.round(img.height * scale));
      const canvas = document.createElement("canvas");
      canvas.width = w;
      canvas.height = h;
      const ctx = canvas.getContext("2d");
      if (!ctx) throw new Error("Canvas unavailable");
      ctx.drawImage(img, 0, 0, w, h);
      for (const q of qualities) {
        best = canvas.toDataURL("image/jpeg", q);
        if (utf8ByteLength(best) <= MAX_SCREENSHOT_BYTES) {
          return best;
        }
      }
    }
    return best;
  } finally {
    URL.revokeObjectURL(url);
  }
}

export function TradeJournalTab({
  defaultSymbol = "BTC",
  startingEquityUsd,
  activeView = "overview",
  livePositions = [],
  loadingPositions = false,
  onRefreshPositions,
  onOpenPositionInTrade,
  onSendIdeaToTicket,
  onIdeasCountChange,
  onReplayOnChart,
}: {
  defaultSymbol?: string;
  startingEquityUsd?: number;
  activeView?: "overview" | "ideas";
  livePositions?: UnifiedOpenPosition[];
  loadingPositions?: boolean;
  onRefreshPositions?: () => void;
  onOpenPositionInTrade?: (pos: UnifiedOpenPosition) => void;
  onSendIdeaToTicket?: (idea: IdeaRecord) => void;
  onIdeasCountChange?: (count: number) => void;
  onReplayOnChart?: (
    venue: string,
    symbol: string,
    entry?: JournalEntry,
  ) => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const [entries, setEntries] = useState<JournalEntry[]>([]);
  const [lessons, setLessons] = useState<LessonRecord[]>([]);
  const [ideas, setIdeas] = useState<IdeaRecord[]>([]);
  const [scopeMode, setScopeMode] = useState<JournalScopeMode>("live");
  const [symbolFilter, setSymbolFilter] = useState("");
  const [outcomeFilter, setOutcomeFilter] = useState("ALL");
  const [sourceFilter, setSourceFilter] = useState("ALL");
  const [tagFilter, setTagFilter] = useState("");
  const [attrDim, setAttrDim] = useState<JournalAttributionDimension>("setup");
  const [selectedDay, setSelectedDay] = useState<string>("");
  const [calMonthOffset, setCalMonthOffset] = useState(0);

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editSetupTag, setEditSetupTag] = useState("");
  const [editTags, setEditTags] = useState("");
  const [editNotes, setEditNotes] = useState("");

  const [logOpen, setLogOpen] = useState(false);
  const [logVenue, setLogVenue] = useState("hyperliquid");
  const [logSymbol, setLogSymbol] = useState(defaultSymbol);
  const [logSide, setLogSide] = useState<"buy" | "sell">("buy");
  const [logQty, setLogQty] = useState("1");
  const [logEntryPx, setLogEntryPx] = useState("");
  const [logExitPx, setLogExitPx] = useState("");
  const [logStopPx, setLogStopPx] = useState("");
  const [logTargetPx, setLogTargetPx] = useState("");
  const [logFeeUsd, setLogFeeUsd] = useState("0");
  const [logPnlUsd, setLogPnlUsd] = useState("");
  const [logMaeUsd, setLogMaeUsd] = useState("");
  const [logMfeUsd, setLogMfeUsd] = useState("");
  const [logSetup, setLogSetup] = useState("");
  const [logTags, setLogTags] = useState("");
  const [logNotes, setLogNotes] = useState("");
  const [logLesson, setLogLesson] = useState("");

  const [detailId, setDetailId] = useState<string | null>(null);
  const [dSetupTag, setDSetupTag] = useState("");
  const [dTags, setDTags] = useState("");
  const [dOutcome, setDOutcome] = useState("CLOSED_WIN");
  const [dEntryPx, setDEntryPx] = useState("");
  const [dExitPx, setDExitPx] = useState("");
  const [dStopPx, setDStopPx] = useState("");
  const [dTargetPx, setDTargetPx] = useState("");
  const [dQty, setDQty] = useState("");
  const [dFeeUsd, setDFeeUsd] = useState("");
  const [dPnlUsd, setDPnlUsd] = useState("");
  const [dMaeUsd, setDMaeUsd] = useState("");
  const [dMfeUsd, setDMfeUsd] = useState("");
  const [dNotes, setDNotes] = useState("");
  const [dLesson, setDLesson] = useState("");
  const [dScreenshots, setDScreenshots] = useState<string[]>([]);
  const [confirmDelete, setConfirmDelete] = useState(false);

  const [shareEntry, setShareEntry] = useState<JournalEntry | null>(null);
  const [shareDataUrl, setShareDataUrl] = useState("");
  const rootRef = useRef<HTMLDivElement | null>(null);

  const [importOpen, setImportOpen] = useState(false);
  const [csvText, setCsvText] = useState("");
  const [importVenue, setImportVenue] = useState("hyperliquid");
  const [importSetupTag, setImportSetupTag] = useState("");
  const [importTags, setImportTags] = useState("");

  const [busy, setBusy] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const refresh = useCallback(async () => {
    if (core.mode !== "ready") return;
    setError("");
    try {
      const [jRes, lRes, iRes] = await Promise.all([
        listDeskJournal(core, {
          symbol: symbolFilter.trim() || undefined,
          outcome: outcomeFilter === "ALL" ? undefined : outcomeFilter,
          source: sourceFilter === "ALL" ? undefined : sourceFilter,
          tag: tagFilter.trim() || undefined,
          limit: 2500,
        }),
        listDeskLessons(core, 100),
        listDeskIdeas(core, { limit: 200 }),
      ]);
      setEntries(jRes.journal ?? []);
      setLessons(lRes.lessons ?? []);
      const nextIdeas = iRes.ideas ?? [];
      setIdeas(nextIdeas);
      onIdeasCountChange?.(nextIdeas.length);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [
    core,
    onIdeasCountChange,
    outcomeFilter,
    sourceFilter,
    symbolFilter,
    tagFilter,
  ]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  useEffect(() => {
    if (!detailId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDetailId(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [detailId]);

  const scopedPositions = useMemo(() => {
    const q = symbolFilter.trim().toLowerCase();
    return livePositions.filter((pos) => {
      if (pos.mode !== scopeMode) return false;
      if (q && !pos.symbol.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [livePositions, scopeMode, symbolFilter]);

  const liveMargin = useLiveMargin();
  const totalUnrealizedUsd =
    scopeMode === "live" && !symbolFilter.trim()
      ? liveMargin
      : scopedPositions.reduce(
          (acc, p) =>
            acc +
            (Number.isFinite(p.unrealizedPnlUsd) ? p.unrealizedPnlUsd : 0),
          0,
        );

  const scopedEntries = useMemo(() => {
    return entries.filter(
      (entry) => classifyJournalEntryMode(entry) === scopeMode,
    );
  }, [entries, scopeMode]);

  const analytics = useMemo(
    () =>
      computeTradeJournalAnalytics(
        scopedEntries,
        Date.now(),
        scopeMode === "paper" && startingEquityUsd && startingEquityUsd > 0
          ? startingEquityUsd
          : 10000,
      ),
    [scopeMode, scopedEntries, startingEquityUsd],
  );
  const equitySvg = useMemo(
    () => buildEquityDrawdownSvg(analytics.equityCurve, 560, 176),
    [analytics.equityCurve],
  );
  const calGrid = useMemo(() => {
    const base = new Date();
    return buildMonthCalendar(
      scopedEntries,
      base.getUTCFullYear(),
      base.getUTCMonth() + calMonthOffset,
    );
  }, [calMonthOffset, scopedEntries]);

  const activeHoursUtc = useMemo(
    () => analytics.byHourUtc.filter((h) => h.trades > 0),
    [analytics.byHourUtc],
  );
  const maxRBinCount = useMemo(
    () => Math.max(1, ...analytics.rHistogram.map((b) => b.count)),
    [analytics.rHistogram],
  );
  const maxHourAbsPnl = useMemo(
    () => Math.max(1, ...activeHoursUtc.map((h) => Math.abs(h.netPnlUsd))),
    [activeHoursUtc],
  );
  const detailEntry = useMemo(
    () => entries.find((e) => e.id === detailId) ?? null,
    [detailId, entries],
  );

  const visibleEntries = useMemo(() => {
    if (!selectedDay) return scopedEntries;
    return scopedEntries.filter((entry) => {
      const ts = entry.closedAt || entry.createdAt || entry.updatedAt || 0;
      if (!ts) return false;
      return new Date(ts).toISOString().slice(0, 10) === selectedDay;
    });
  }, [scopedEntries, selectedDay]);

  const attrRows = useMemo(() => {
    switch (attrDim) {
      case "tag":
        return analytics.byTag;
      case "symbol":
        return analytics.bySymbol;
      case "source":
        return analytics.bySource;
      default:
        return analytics.bySetup;
    }
  }, [analytics, attrDim]);

  async function handleSyncFills() {
    if (core.mode !== "ready" || syncing) return;
    setSyncing(true);
    setError("");
    setNotice("");
    try {
      const res = await syncDeskJournal(core);
      setNotice(
        `${t("Synced fills")}: ${res.synced} ${t("new")} · ${res.total} ${t("total")}`,
      );
      await refresh();
      onRefreshPositions?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSyncing(false);
    }
  }

  async function handleImportCSV(e: React.FormEvent) {
    e.preventDefault();
    if (!csvText.trim() || busy) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await importDeskJournalCSV(core, {
        csv: csvText,
        venue: importVenue,
        setupTag: importSetupTag.trim() || undefined,
        tags: importTags
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
      });
      const warnText =
        res.warnings && res.warnings.length > 0
          ? ` (${res.warnings.slice(0, 2).join("; ")})`
          : "";
      setNotice(
        `${t("Imported trades")}: ${res.imported} · ${t("Skipped")}: ${res.skipped}${warnText}`,
      );
      setCsvText("");
      setImportOpen(false);
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleCsvFileSelected(file: File | undefined) {
    if (!file) return;
    try {
      const text = await file.text();
      setCsvText(text);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  function startEditEntry(entry: JournalEntry) {
    setEditingId(entry.id);
    setEditSetupTag(entry.setupTag || "");
    setEditTags((entry.tags ?? []).join(", "));
    setEditNotes(entry.notes || "");
  }

  async function handleSaveAnnotation(id: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const updated = await annotateDeskJournal(core, id, {
        setupTag: editSetupTag.trim(),
        tags: editTags
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
        notes: editNotes.trim(),
      });
      setEntries((prev) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      setEditingId(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  function openDetailDrawer(entry: JournalEntry) {
    setDetailId(entry.id);
    setConfirmDelete(false);
    setDSetupTag(entry.setupTag || "");
    setDTags((entry.tags ?? []).join(", "));
    setDOutcome(entry.outcome || "CLOSED_WIN");
    setDEntryPx(String(entry.entryPrice ?? ""));
    setDExitPx(String(entry.exitPrice ?? ""));
    setDStopPx(entry.stopPrice ? String(entry.stopPrice) : "");
    setDTargetPx(entry.targetPrice ? String(entry.targetPrice) : "");
    setDQty(String(entry.quantity ?? ""));
    setDFeeUsd(String(entry.feeUsd ?? 0));
    setDPnlUsd(String(entry.pnlUsd ?? 0));
    setDMaeUsd(entry.maeUsd ? String(entry.maeUsd) : "");
    setDMfeUsd(entry.mfeUsd ? String(entry.mfeUsd) : "");
    setDNotes(entry.notes || "");
    setDLesson(entry.lesson || "");
    setDScreenshots(
      Array.isArray(entry.screenshots) ? [...entry.screenshots] : [],
    );
  }

  async function handleSaveDetail(e: React.FormEvent) {
    e.preventDefault();
    if (!detailEntry || busy) return;
    setBusy(true);
    setError("");
    try {
      const entryP = Number(dEntryPx);
      const exitP = dExitPx.trim() ? Number(dExitPx) : 0;
      const stopP = dStopPx.trim() ? Number(dStopPx) : 0;
      const targetP = dTargetPx.trim() ? Number(dTargetPx) : 0;
      const qtyV = Number(dQty);
      const feeV = dFeeUsd.trim() ? Number(dFeeUsd) : 0;
      const pnlV = dPnlUsd.trim() ? Number(dPnlUsd) : 0;
      const maeV = dMaeUsd.trim() ? Number(dMaeUsd) : 0;
      const mfeV = dMfeUsd.trim() ? Number(dMfeUsd) : 0;
      const updated = await annotateDeskJournal(core, detailEntry.id, {
        setupTag: dSetupTag.trim(),
        tags: dTags
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
        outcome: dOutcome,
        ...(Number.isFinite(entryP) && entryP > 0
          ? { entryPrice: entryP }
          : {}),
        ...(Number.isFinite(exitP) && exitP >= 0 ? { exitPrice: exitP } : {}),
        ...(Number.isFinite(stopP) && stopP >= 0 ? { stopPrice: stopP } : {}),
        ...(Number.isFinite(targetP) && targetP >= 0
          ? { targetPrice: targetP }
          : {}),
        ...(Number.isFinite(qtyV) && qtyV > 0 ? { quantity: qtyV } : {}),
        ...(Number.isFinite(feeV) ? { feeUsd: feeV } : {}),
        ...(Number.isFinite(pnlV) ? { pnlUsd: pnlV } : {}),
        ...(Number.isFinite(maeV) && maeV >= 0 ? { maeUsd: maeV } : {}),
        ...(Number.isFinite(mfeV) && mfeV >= 0 ? { mfeUsd: mfeV } : {}),
        notes: dNotes.trim(),
        lesson: dLesson.trim(),
        screenshots: dScreenshots.slice(0, 4),
      });
      setEntries((prev) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      setNotice(t("Saved"));
      setDetailId(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteTrade(id: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await deleteDeskJournalEntry(core, id);
      setEntries((prev) => prev.filter((item) => item.id !== id));
      setDetailId(null);
      setConfirmDelete(false);
      setNotice(t("Deleted"));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  function resetLogTradeForm(sym = defaultSymbol) {
    setLogVenue(isLikelySolanaMint(sym) ? "solana" : "hyperliquid");
    setLogSymbol(sym);
    setLogSide("buy");
    setLogQty("1");
    setLogEntryPx("");
    setLogExitPx("");
    setLogStopPx("");
    setLogTargetPx("");
    setLogFeeUsd("0");
    setLogPnlUsd("");
    setLogMaeUsd("");
    setLogMfeUsd("");
    setLogSetup("");
    setLogTags("");
    setLogNotes("");
    setLogLesson("");
  }

  async function handleCreateManualTrade(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    const entryP = Number(logEntryPx);
    const exitP = logExitPx.trim() ? Number(logExitPx) : NaN;
    const qtyV = Number(logQty);
    const hasExplicitPnl = logPnlUsd.trim() !== "";
    const pnlV = hasExplicitPnl ? Number(logPnlUsd) : NaN;
    if (
      !logSymbol.trim() ||
      !Number.isFinite(entryP) ||
      entryP <= 0 ||
      !Number.isFinite(qtyV) ||
      qtyV <= 0
    ) {
      setError(t("Symbol, entry price, and quantity are required"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const stopP = logStopPx.trim() ? Number(logStopPx) : 0;
      const targetP = logTargetPx.trim() ? Number(logTargetPx) : 0;
      const feeV = logFeeUsd.trim() ? Number(logFeeUsd) : 0;
      const maeV = logMaeUsd.trim() ? Number(logMaeUsd) : 0;
      const mfeV = logMfeUsd.trim() ? Number(logMfeUsd) : 0;
      const cleanFee = Number.isFinite(feeV) ? feeV : 0;
      const net =
        hasExplicitPnl && Number.isFinite(pnlV)
          ? pnlV
          : Number.isFinite(exitP) && exitP > 0
            ? (logSide === "buy" ? exitP - entryP : entryP - exitP) * qtyV -
              cleanFee
            : 0;
      const initialRisk =
        Number.isFinite(stopP) && stopP > 0 && Math.abs(entryP - stopP) > 0
          ? Math.abs(entryP - stopP) * qtyV
          : 0;
      const rawSym = logSymbol.trim();
      const normalizedSym = isLikelySolanaMint(rawSym)
        ? rawSym
        : rawSym.toUpperCase();
      const now = Date.now();
      await createDeskJournalEntry(core, {
        source: logVenue === "paper" ? "paper" : "manual",
        venue: logVenue,
        mode: logVenue === "paper" ? "paper" : "manual",
        symbol: normalizedSym,
        side: logSide,
        entryPrice: entryP,
        exitPrice: Number.isFinite(exitP) && exitP > 0 ? exitP : entryP,
        stopPrice: Number.isFinite(stopP) && stopP > 0 ? stopP : undefined,
        targetPrice:
          Number.isFinite(targetP) && targetP > 0 ? targetP : undefined,
        quantity: qtyV,
        initialRiskUsd:
          initialRisk > 0 ? Number(initialRisk.toFixed(2)) : undefined,
        feeUsd: cleanFee,
        pnlUsd: Number(net.toFixed(2)),
        pnlR:
          initialRisk > 0 ? Number((net / initialRisk).toFixed(2)) : undefined,
        maeUsd: Number.isFinite(maeV) && maeV > 0 ? maeV : undefined,
        mfeUsd: Number.isFinite(mfeV) && mfeV > 0 ? mfeV : undefined,
        outcome:
          net > 0.0001
            ? "CLOSED_WIN"
            : net < -0.0001
              ? "CLOSED_LOSS"
              : "CLOSED_FLAT",
        setupTag: logSetup.trim() || "manual",
        tags: logTags
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
        notes: logNotes.trim(),
        lesson: logLesson.trim(),
        createdAt: now,
        closedAt: now,
      });
      setLogOpen(false);
      resetLogTradeForm(defaultSymbol);
      setNotice(t("Trade logged"));
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleAttachScreenshotFiles(
    files: FileList | null | undefined,
  ) {
    if (!files || files.length === 0) return;
    const room = 4 - dScreenshots.length;
    if (room <= 0) return;
    try {
      const next: string[] = [];
      let totalBytes = dScreenshots.reduce(
        (acc, src) => acc + utf8ByteLength(src),
        0,
      );
      let rejectedType = false;
      let rejectedSize = false;
      for (const f of Array.from(files).slice(0, room)) {
        if (!f.type.startsWith("image/")) {
          rejectedType = true;
          continue;
        }
        const encoded = await resizeImageFileToDataUrl(f);
        const bytes = utf8ByteLength(encoded);
        if (
          bytes > MAX_SCREENSHOT_BYTES ||
          totalBytes + bytes > MAX_SCREENSHOTS_TOTAL_BYTES
        ) {
          rejectedSize = true;
          continue;
        }
        totalBytes += bytes;
        next.push(encoded);
      }
      if (next.length > 0) {
        setDScreenshots((prev) => [...prev, ...next].slice(0, 4));
      }
      if (rejectedSize) {
        setError(t("Image exceeds 256 KB or 800 KB total screenshot budget"));
      } else if (rejectedType) {
        setError(t("Only image files can be attached"));
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  function openShareCard(entry: JournalEntry) {
    setShareEntry(entry);
    const canvas = document.createElement("canvas");
    canvas.width = 760;
    canvas.height = 420;
    const ctx2d = canvas.getContext("2d");
    if (!ctx2d) return;
    const cs = getComputedStyle(rootRef.current || document.documentElement);
    const bg = cs.getPropertyValue("--wt-bg").trim() || "Canvas";
    const panel = cs.getPropertyValue("--wt-surface").trim() || "Canvas";
    const text = cs.getPropertyValue("--wt-text").trim() || "CanvasText";
    const muted = cs.getPropertyValue("--wt-muted").trim() || "GrayText";
    const pos = cs.getPropertyValue("--wt-ok").trim() || "Green";
    const neg = cs.getPropertyValue("--wt-danger").trim() || "Red";
    const border = cs.getPropertyValue("--wt-border").trim() || "GrayText";

    ctx2d.fillStyle = bg;
    ctx2d.fillRect(0, 0, canvas.width, canvas.height);
    ctx2d.fillStyle = panel;
    ctx2d.strokeStyle = border;
    ctx2d.lineWidth = 2;
    ctx2d.fillRect(28, 28, 704, 364);
    ctx2d.strokeRect(28, 28, 704, 364);

    ctx2d.fillStyle = muted;
    ctx2d.font = "600 14px Inter, sans-serif";
    ctx2d.fillText("FASED TRADE JOURNAL", 56, 68);
    ctx2d.fillText(
      `${(entry.venue || "hyperliquid").toUpperCase()} · ${entry.setupTag || "manual"}`,
      56,
      92,
    );

    ctx2d.fillStyle = text;
    ctx2d.font = "700 32px Inter, sans-serif";
    ctx2d.fillText(`${entry.symbol} · ${entry.side}`, 56, 148);

    const win = entry.pnlUsd >= 0;
    ctx2d.fillStyle = win ? pos : neg;
    ctx2d.font = "700 44px monospace";
    ctx2d.fillText(
      `${fmtUsdSigned(entry.pnlUsd)} (${formatJournalR(entry, t("No SL"))})`,
      56,
      212,
    );

    ctx2d.fillStyle = text;
    ctx2d.font = "500 18px monospace";
    ctx2d.fillText(
      `Entry: ${formatJournalPrice(entry.entryPrice)}   Exit: ${formatJournalPrice(entry.exitPrice ?? entry.entryPrice)}   Qty: ${entry.quantity.toFixed(4)}`,
      56,
      274,
    );
    ctx2d.fillStyle = muted;
    ctx2d.font = "400 15px Inter, sans-serif";
    const summaryLine = (entry.lesson || entry.notes || "").slice(0, 74);
    if (summaryLine) {
      ctx2d.fillText(summaryLine, 56, 326);
    }
    ctx2d.fillText(
      new Date(entry.closedAt || entry.createdAt || Date.now()).toUTCString(),
      56,
      362,
    );
    setShareDataUrl(canvas.toDataURL("image/png"));
  }

  function handleSelectAttributionRow(key: string) {
    if (key === "untagged" || key === "UNKNOWN") return;
    if (attrDim === "source") {
      setSourceFilter((prev) => (prev === key ? "ALL" : key));
    } else if (attrDim === "symbol") {
      setSymbolFilter((prev) => (prev === key ? "" : key));
    } else {
      setTagFilter((prev) => (prev === key ? "" : key));
    }
  }

  const netPositive = analytics.summary.netPnlUsd >= 0;

  if (activeView === "ideas") {
    return (
      <div className="jrn-container" ref={rootRef}>
        <JournalIdeasSection
          ideas={ideas}
          lessons={lessons}
          defaultSymbol={defaultSymbol}
          onChanged={refresh}
          onSendIdeaToTicket={onSendIdeaToTicket}
        />
      </div>
    );
  }

  return (
    <div className="jrn-container" ref={rootRef}>
      {/* Top Bar: Ledger scope + Inline Filters + Actions */}
      <div className="jrn-topbar">
        <div className="jrn-topbar-left">
          <div
            className="jrn-scope-seg"
            role="group"
            aria-label={t("Ledger scope")}
          >
            {(
              [
                ["live", t("Live")],
                ["paper", t("Paper")],
                ["testnet", t("Testnet")],
                ["replay", t("Replay")],
                ["observed", t("Observed")],
              ] as const
            ).map(([modeId, label]) => (
              <button
                key={modeId}
                type="button"
                className={`jrn-scope-btn ${scopeMode === modeId ? "is-active" : ""}`}
                data-testid={`journal-scope-${modeId}`}
                aria-pressed={scopeMode === modeId}
                onClick={() => setScopeMode(modeId)}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="jrn-filter-inline">
            <input
              aria-label={t("Symbol")}
              value={symbolFilter}
              onChange={(e) => setSymbolFilter(e.target.value)}
              placeholder={t("Symbol")}
            />
            <select
              aria-label={t("Outcome")}
              value={outcomeFilter}
              onChange={(e) => setOutcomeFilter(e.target.value)}
            >
              <option value="ALL">{t("All outcomes")}</option>
              <option value="CLOSED_WIN">{t("Closed win")}</option>
              <option value="CLOSED_LOSS">{t("Closed loss")}</option>
              <option value="CLOSED_FLAT">{t("Closed flat")}</option>
              <option value="TARGET_HIT">TARGET_HIT</option>
              <option value="STOPPED_OUT">STOPPED_OUT</option>
              <option value="REJECTED">{t("Rejected")}</option>
            </select>
            <select
              aria-label={t("Source")}
              value={sourceFilter}
              onChange={(e) => setSourceFilter(e.target.value)}
              data-testid="journal-source-filter"
            >
              <option value="ALL">{t("All sources")}</option>
              <option value="paper">{t("Paper")}</option>
              <option value="hyperliquid">Hyperliquid</option>
              <option value="lighter">Lighter</option>
              <option value="trade">Trade Engine</option>
              <option value="solana">Solana</option>
              <option value="csv">CSV</option>
            </select>
            <input
              aria-label={t("Tags")}
              value={tagFilter}
              onChange={(e) => setTagFilter(e.target.value)}
              placeholder={t("Filter tag")}
              data-testid="journal-tag-filter"
            />
          </div>
        </div>

        <div className="jrn-topbar-actions">
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-sync-btn"
            disabled={syncing || core.mode !== "ready"}
            onClick={() => void handleSyncFills()}
          >
            <RefreshCw size={13} className={syncing ? "spin" : ""} />
            {t("Sync fills")}
          </button>
          <button
            type="button"
            className="trade-mini-btn is-primary"
            data-testid="journal-log-btn"
            onClick={() => {
              resetLogTradeForm(defaultSymbol);
              setLogOpen(true);
            }}
          >
            <Plus size={13} />
            {t("Log trade")}
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-import-btn"
            onClick={() => setImportOpen(true)}
          >
            <Upload size={13} />
            {t("Import CSV")}
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-export-btn"
            disabled={scopedEntries.length === 0}
            onClick={() => downloadJournalCsv(scopedEntries)}
          >
            <Download size={13} />
            {t("Export CSV")}
          </button>
          <button
            type="button"
            className="trade-mini-btn"
            data-testid="journal-template-btn"
            onClick={downloadJournalCsvTemplate}
          >
            <Download size={13} />
            {t("Template")}
          </button>
        </div>
      </div>

      {error && (
        <div className="trd-error" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="trd-journal-notice" role="status">
          {notice}
        </div>
      )}

      {/* Flat 6-KPI Performance Band (#mine/portfolio style) */}
      <div className="jrn-kpi-band" data-testid="journal-kpi-strip">
        <div className="jrn-kpi-cell">
          <span className="jrn-kpi-label">{t("Net PnL")}</span>
          <strong
            className={`jrn-kpi-value mono ${netPositive ? "wt-pos" : "wt-neg"}`}
          >
            {fmtUsdSigned(analytics.summary.netPnlUsd)}
          </strong>
          <span className="jrn-kpi-sub mono">
            {scopedPositions.length > 0
              ? `${t("Open")}: ${totalUnrealizedUsd == null ? "—" : fmtUsdSigned(totalUnrealizedUsd)}`
              : `${analytics.summary.closedCount} ${t("closed")}`}
          </span>
        </div>
        <div className="jrn-kpi-cell">
          <span className="jrn-kpi-label">{t("Win rate")}</span>
          <strong className="jrn-kpi-value mono">
            {analytics.summary.winRatePct.toFixed(1)}%
          </strong>
          <span className="jrn-kpi-sub mono">
            {analytics.summary.wins}W / {analytics.summary.losses}L
          </span>
        </div>
        <div className="jrn-kpi-cell">
          <span className="jrn-kpi-label">{t("Profit factor")}</span>
          <strong className="jrn-kpi-value mono">
            {analytics.summary.profitFactor === null
              ? "∞"
              : analytics.summary.profitFactor.toFixed(2)}
          </strong>
          <span className="jrn-kpi-sub mono">
            {t("Best")} {fmtCompactCellUsd(analytics.summary.bestTradeUsd)}
          </span>
        </div>
        <div className="jrn-kpi-cell">
          <span className="jrn-kpi-label">{t("Expectancy")}</span>
          <strong
            className={`jrn-kpi-value mono ${analytics.summary.expectancyUsd >= 0 ? "wt-pos" : "wt-neg"}`}
          >
            {fmtUsdSigned(analytics.summary.expectancyUsd)}
          </strong>
          <span className="jrn-kpi-sub mono">
            {analytics.summary.rTradeCount > 0
              ? `${analytics.summary.avgR >= 0 ? "+" : ""}${analytics.summary.avgR.toFixed(2)}R`
              : t("No SL")}
          </span>
        </div>
        <div className="jrn-kpi-cell">
          <span className="jrn-kpi-label">{t("Max drawdown")}</span>
          <strong className="jrn-kpi-value mono wt-neg">
            -{fmtUsdAbs(analytics.summary.maxDrawdownUsd)}
          </strong>
          <span className="jrn-kpi-sub mono">
            {analytics.summary.maxDrawdownPct.toFixed(1)}%
          </span>
        </div>
        <div className="jrn-kpi-cell">
          <span className="jrn-kpi-label">{t("Fees")}</span>
          <strong className="jrn-kpi-value mono">
            {fmtUsdAbs(analytics.summary.totalFeesUsd)}
          </strong>
          <span className="jrn-kpi-sub mono">
            <span className="wt-neg">
              -{fmtUsdAbs(analytics.summary.avgMaeUsd)}
            </span>{" "}
            /{" "}
            <span className="wt-pos">
              +{fmtUsdAbs(analytics.summary.avgMfeUsd)}
            </span>
          </span>
        </div>
      </div>

      {/* Live Open Positions Strip (Paper + Hyperliquid + Lighter) */}
      <section className="jrn-section" data-testid="journal-open-positions">
        <header className="jrn-section-head">
          <div className="jrn-section-title">
            <h2>
              <Activity size={15} aria-hidden="true" />
              {t("Open Positions")}
            </h2>
            <span className="jrn-count-pill mono">
              {scopedPositions.length}
            </span>
            {scopedPositions.length > 0 && (
              <span
                className={`mono ${(totalUnrealizedUsd ?? 0) >= 0 ? "wt-pos" : "wt-neg"}`}
              >
                {totalUnrealizedUsd == null
                  ? "—"
                  : fmtUsdSigned(totalUnrealizedUsd)}
              </span>
            )}
          </div>
          {onRefreshPositions && (
            <button
              type="button"
              className="f-icon-btn"
              aria-label={t("Refresh")}
              title={t("Refresh")}
              disabled={loadingPositions}
              onClick={onRefreshPositions}
            >
              <RefreshCw
                size={13}
                className={loadingPositions ? "spin" : undefined}
                aria-hidden="true"
              />
            </button>
          )}
        </header>

        {scopedPositions.length === 0 ? (
          <div className="jrn-empty-strip">
            <span>{t("No open positions in this scope.")}</span>
          </div>
        ) : (
          <div className="jrn-table-wrap">
            <table className="jrn-table">
              <thead>
                <tr>
                  <th>{t("Account")}</th>
                  <th>{t("Market")}</th>
                  <th>{t("Side")}</th>
                  <th className="is-num">{t("Size")}</th>
                  <th className="is-num">
                    {t("Entry")} → {t("Mark")}
                  </th>
                  <th className="is-num">{t("Unrealized PnL")}</th>
                  <th className="is-num">{t("Action")}</th>
                </tr>
              </thead>
              <tbody>
                {scopedPositions.map((pos) => (
                  <tr key={pos.key}>
                    <td>
                      <span className="jrn-acct-cell">
                        <span className={`jrn-mode-badge is-${pos.mode}`}>
                          {pos.mode === "paper"
                            ? t("Paper")
                            : pos.mode === "testnet"
                              ? t("Testnet")
                              : t("Live")}
                        </span>
                        <span>{pos.accountLabel}</span>
                      </span>
                    </td>
                    <td>
                      <div className="jrn-mkt-cell">
                        <MarketAssetIcon
                          symbol={pos.symbol}
                          venue={pos.venue}
                          size={20}
                        />
                        <div className="jrn-mkt-cell-meta">
                          <strong>{pos.symbol}</strong>
                          <span>{venueDisplayName(pos.venue)}</span>
                        </div>
                      </div>
                    </td>
                    <td>
                      <span
                        className={`jrn-side-pill ${pos.side === "short" ? "is-short" : "is-long"}`}
                      >
                        {pos.side === "short" ? t("Short") : t("Long")}
                        {pos.leverage ? ` ${pos.leverage}x` : ""}
                      </span>
                    </td>
                    <td className="is-num mono">
                      {pos.size >= 100
                        ? pos.size.toFixed(2)
                        : pos.size.toFixed(4)}
                    </td>
                    <td className="is-num mono">
                      {formatJournalPrice(pos.entryPrice)} →{" "}
                      {formatJournalPrice(pos.markPrice || pos.entryPrice)}
                    </td>
                    <td
                      className={`is-num mono ${pos.unrealizedPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                    >
                      {fmtUsdSigned(pos.unrealizedPnlUsd)}
                      {typeof pos.roePct === "number" &&
                      Number.isFinite(pos.roePct)
                        ? ` (${pos.roePct >= 0 ? "+" : ""}${pos.roePct.toFixed(1)}%)`
                        : ""}
                    </td>
                    <td className="is-num">
                      {onOpenPositionInTrade && (
                        <button
                          type="button"
                          className="trade-mini-btn"
                          data-testid={`journal-open-pos-${pos.symbol}`}
                          onClick={() => onOpenPositionInTrade(pos)}
                        >
                          {t("Open in Trade")}
                          <ArrowUpRight size={12} aria-hidden="true" />
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Equity & Drawdown + Calendar Heatmap */}
      <div className="jrn-grid-analytics">
        <section className="jrn-section" data-testid="journal-equity-card">
          <header className="jrn-section-head">
            <div className="jrn-section-title">
              <h2>
                <TrendingUp size={15} aria-hidden="true" />
                {t("Equity & drawdown")}
              </h2>
              <span className="jrn-count-pill mono">
                {analytics.summary.closedCount} {t("closed")}
              </span>
            </div>
          </header>
          {analytics.equityCurve.length === 0 ? (
            <div className="jrn-empty-strip">
              <span>{t("No closed trades in filter yet.")}</span>
            </div>
          ) : (
            <div className="trd-chart-frame">
              <svg
                className="trd-journal-svg"
                viewBox={`0 0 ${equitySvg.width} ${equitySvg.height}`}
                role="img"
                aria-label={t("Equity & drawdown")}
              >
                <line
                  x1={12}
                  x2={equitySvg.width - 12}
                  y1={equitySvg.zeroY}
                  y2={equitySvg.zeroY}
                  stroke="var(--wt-border)"
                  strokeDasharray="3 3"
                />
                <path
                  d={equitySvg.areaPath}
                  fill={netPositive ? "var(--wt-ok)" : "var(--wt-danger)"}
                  fillOpacity={0.14}
                />
                <path
                  d={equitySvg.equityPath}
                  fill="none"
                  stroke={netPositive ? "var(--wt-ok)" : "var(--wt-danger)"}
                  strokeWidth={2}
                />
                <path
                  d={equitySvg.drawdownPath}
                  fill="none"
                  stroke="var(--wt-danger)"
                  strokeOpacity={0.65}
                  strokeDasharray="4 3"
                  strokeWidth={1.3}
                />
              </svg>
              <div className="trd-journal-chart-meta mono">
                <span>
                  {t("Best")}: {fmtUsdSigned(analytics.summary.bestTradeUsd)}
                </span>
                <span>
                  {t("Worst")}: {fmtUsdSigned(analytics.summary.worstTradeUsd)}
                </span>
                <span>
                  {t("Drawdown")}: {analytics.summary.maxDrawdownPct.toFixed(1)}
                  %
                </span>
              </div>
            </div>
          )}
        </section>

        <section className="jrn-section" data-testid="journal-calendar-card">
          <header className="jrn-section-head">
            <div className="jrn-section-title">
              <h2>
                <Calendar size={14} aria-hidden="true" />
                {t("Calendar heatmap")}
              </h2>
            </div>
            <div className="trd-cal-nav">
              {selectedDay && (
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => setSelectedDay("")}
                >
                  {selectedDay} <X size={11} />
                </button>
              )}
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Previous month")}
                data-testid="journal-cal-prev"
                onClick={() => setCalMonthOffset((v) => v - 1)}
              >
                <ArrowLeft size={12} />
              </button>
              <span
                className="mono trd-cal-month"
                data-testid="journal-cal-label"
              >
                {calGrid.label}
              </span>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Next month")}
                data-testid="journal-cal-next"
                onClick={() => setCalMonthOffset((v) => v + 1)}
              >
                <ArrowRight size={12} />
              </button>
              {calMonthOffset !== 0 && (
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => setCalMonthOffset(0)}
                >
                  {t("Today")}
                </button>
              )}
            </div>
          </header>
          <div className="trd-cal-weekdays">
            {["M", "T", "W", "T", "F", "S", "S"].map((d, idx) => (
              <span key={idx}>{d}</span>
            ))}
          </div>
          <div className="trd-cal-grid">
            {calGrid.days.map((day) => {
              const cls =
                day.count === 0
                  ? ""
                  : day.pnlUsd > 0.0001
                    ? "is-pos"
                    : day.pnlUsd < -0.0001
                      ? "is-neg"
                      : "is-flat";
              const active = selectedDay === day.date;
              return (
                <button
                  key={day.date}
                  type="button"
                  className={`trd-cal-cell ${cls}${!day.inMonth ? " is-outside" : ""}${active ? " is-selected" : ""}`}
                  title={`${day.date} · ${day.count} trades (${day.wins}W/${day.losses}L) · ${fmtUsdSigned(day.pnlUsd)}`}
                  onClick={() =>
                    setSelectedDay((prev) =>
                      prev === day.date ? "" : day.date,
                    )
                  }
                >
                  <span className="trd-cal-day">{day.dayOfMonth}</span>
                  <span className="trd-cal-pnl mono">
                    {day.count > 0 ? fmtCompactCellUsd(day.pnlUsd) : "—"}
                  </span>
                </button>
              );
            })}
          </div>
        </section>
      </div>

      {/* Closed Trades Flat Hairline Table (ZERO nested scroll box) */}
      <section className="jrn-section" data-testid="desk-journal-list">
        <header className="jrn-section-head">
          <div className="jrn-section-title">
            <h2>{t("Closed Trades")}</h2>
            <span className="jrn-count-pill mono">{visibleEntries.length}</span>
            {selectedDay && (
              <span className="jrn-count-pill mono">{selectedDay}</span>
            )}
          </div>
        </header>

        {visibleEntries.length === 0 ? (
          <div className="jrn-empty-strip">
            <span>{t("No journal entries yet.")}</span>
          </div>
        ) : (
          <div className="jrn-table-wrap">
            <table className="jrn-table">
              <thead>
                <tr>
                  <th>{t("Date")}</th>
                  <th>{t("Mode")}</th>
                  <th>{t("Market")}</th>
                  <th>{t("Side")}</th>
                  <th className="is-num">
                    {t("Entry")} → {t("Exit")}
                  </th>
                  <th className="is-num">{t("Qty")}</th>
                  <th className="is-num">{t("Net PnL")}</th>
                  <th>{t("Setup & Tags")}</th>
                  <th className="is-num">{t("Actions")}</th>
                </tr>
              </thead>
              <tbody>
                {visibleEntries.map((entry) => {
                  const outcomeKind = normalizeJournalEntryOutcome(entry);
                  const modeKind = classifyJournalEntryMode(entry);
                  const isEditing = editingId === entry.id;
                  const sideLow = (entry.side || "").toLowerCase();
                  const isShort = sideLow === "sell" || sideLow === "short";
                  return (
                    <Fragment key={entry.id}>
                      <tr>
                        <td className="mono subtle">
                          {fmtShortDate(
                            entry.closedAt ||
                              entry.createdAt ||
                              entry.updatedAt,
                          )}
                        </td>
                        <td>
                          <span className={`jrn-mode-badge is-${modeKind}`}>
                            {t(journalModes[modeKind])}
                          </span>
                        </td>
                        <td>
                          <div className="jrn-mkt-cell">
                            <MarketAssetIcon
                              symbol={entry.symbol}
                              venue={entry.venue}
                              size={20}
                            />
                            <div className="jrn-mkt-cell-meta">
                              <strong>{entry.symbol}</strong>
                              <span>
                                {venueDisplayName(entry.venue || "hyperliquid")}
                                {entry.source ? ` · ${entry.source}` : ""}
                              </span>
                            </div>
                          </div>
                        </td>
                        <td>
                          <span
                            className={`jrn-side-pill ${isShort ? "is-short" : "is-long"}`}
                          >
                            {entry.side}
                          </span>
                        </td>
                        <td className="is-num mono">
                          {formatJournalPrice(entry.entryPrice)} →{" "}
                          {formatJournalPrice(
                            entry.exitPrice ?? entry.entryPrice,
                          )}
                        </td>
                        <td className="is-num mono">
                          {entry.quantity.toFixed(4)}
                        </td>
                        <td
                          className={`is-num mono ${outcomeKind === "WIN" ? "wt-pos" : outcomeKind === "LOSS" ? "wt-neg" : "subtle"}`}
                        >
                          <div>{fmtUsdSigned(entry.pnlUsd)}</div>
                          <div className="subtle">
                            {formatJournalR(entry, t("No SL"))}
                          </div>
                        </td>
                        <td>
                          <div className="trd-tag-row">
                            {entry.setupTag && (
                              <span className="trd-badge trd-badge-setup">
                                {entry.setupTag}
                              </span>
                            )}
                            {(entry.tags ?? []).map((tag) => (
                              <button
                                key={tag}
                                type="button"
                                className="trd-tag-chip"
                                onClick={() =>
                                  setTagFilter((prev) =>
                                    prev === tag ? "" : tag,
                                  )
                                }
                              >
                                #{tag}
                              </button>
                            ))}
                          </div>
                          {(entry.notes || entry.lesson || entry.reason) && (
                            <div className="subtle">
                              {entry.notes || entry.lesson || entry.reason}
                            </div>
                          )}
                        </td>
                        <td className="is-num">
                          <div className="jrn-row-actions">
                            <button
                              type="button"
                              className="trade-mini-btn"
                              aria-label={`${t("Details")} ${entry.symbol} ${entry.id}`}
                              data-testid={`journal-detail-btn-${entry.id}`}
                              onClick={() => openDetailDrawer(entry)}
                            >
                              {t("Details")}
                            </button>
                            <button
                              type="button"
                              className="trade-mini-btn"
                              aria-label={`${t("Edit")} ${entry.symbol} ${entry.id}`}
                              onClick={() =>
                                isEditing
                                  ? setEditingId(null)
                                  : startEditEntry(entry)
                              }
                            >
                              <Pencil size={12} />
                              {t("Edit")}
                            </button>
                            {onReplayOnChart && (
                              <button
                                type="button"
                                className="trade-mini-btn"
                                aria-label={`${t("Chart")} ${entry.symbol}`}
                                data-testid={`journal-replay-btn-${entry.id}`}
                                onClick={() =>
                                  onReplayOnChart(
                                    normalizeReplayVenue(
                                      entry.venue || "",
                                      entry.symbol,
                                    ),
                                    entry.symbol,
                                    entry,
                                  )
                                }
                              >
                                <CandlestickChart size={12} />
                                {t("Chart")}
                              </button>
                            )}
                          </div>
                        </td>
                      </tr>

                      {isEditing && (
                        <tr className="jrn-inline-edit-row">
                          <td colSpan={9}>
                            <div className="jrn-inline-edit-grid">
                              <label>
                                <span>{t("Setup tag")}</span>
                                <input
                                  value={editSetupTag}
                                  onChange={(e) =>
                                    setEditSetupTag(e.target.value)
                                  }
                                  placeholder="vwap-breakout"
                                  data-testid="journal-edit-setup"
                                />
                              </label>
                              <label>
                                <span>{t("Tags")}</span>
                                <input
                                  value={editTags}
                                  onChange={(e) => setEditTags(e.target.value)}
                                  placeholder="trend, a-plus"
                                  data-testid="journal-edit-tags"
                                />
                              </label>
                              <label>
                                <span>{t("Notes")}</span>
                                <input
                                  value={editNotes}
                                  onChange={(e) => setEditNotes(e.target.value)}
                                  placeholder={t("Execution review note")}
                                  data-testid="journal-edit-notes"
                                />
                              </label>
                              <div className="jrn-row-actions">
                                <button
                                  type="button"
                                  className="trade-mini-btn"
                                  onClick={() => setEditingId(null)}
                                >
                                  {t("Cancel")}
                                </button>
                                <button
                                  type="button"
                                  className="trade-mini-btn is-primary"
                                  disabled={busy}
                                  data-testid="journal-edit-save"
                                  onClick={() =>
                                    void handleSaveAnnotation(entry.id)
                                  }
                                >
                                  <Check size={12} />
                                  {t("Save")}
                                </button>
                              </div>
                            </div>
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Attribution Breakdown */}
      <section className="jrn-section" data-testid="journal-attribution-card">
        <header className="jrn-section-head">
          <div className="jrn-section-title">
            <h2>
              <Tag size={15} aria-hidden="true" />
              {t("Attribution")}
            </h2>
          </div>
          <div
            className="jrn-attr-tabs"
            role="tablist"
            aria-label={t("Attribution")}
          >
            {(
              [
                ["setup", t("Setups")],
                ["tag", t("Tags")],
                ["symbol", t("Symbols")],
                ["source", t("Sources")],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={attrDim === key}
                className={`jrn-attr-tab ${attrDim === key ? "is-selected" : ""}`}
                onClick={() => setAttrDim(key)}
              >
                {label}
              </button>
            ))}
          </div>
        </header>
        {attrRows.length === 0 ? (
          <div className="jrn-empty-strip">
            <span>{t("No attribution buckets yet.")}</span>
          </div>
        ) : (
          <div className="jrn-table-wrap">
            <table className="jrn-table">
              <thead>
                <tr>
                  <th>{t("Bucket")}</th>
                  <th className="is-num">{t("Trades")}</th>
                  <th className="is-num">{t("Win rate")}</th>
                  <th className="is-num">{t("Avg R")}</th>
                  <th className="is-num">{t("Profit factor")}</th>
                  <th className="is-num">{t("Net PnL")}</th>
                </tr>
              </thead>
              <tbody>
                {attrRows.slice(0, 12).map((row) => (
                  <tr
                    key={row.key}
                    onClick={() => handleSelectAttributionRow(row.key)}
                  >
                    <td className="mono">{row.key}</td>
                    <td className="is-num mono">{row.trades}</td>
                    <td className="is-num mono">
                      {row.winRatePct.toFixed(0)}%
                    </td>
                    <td className="is-num mono">
                      {row.rTradeCount > 0
                        ? `${row.avgR >= 0 ? "+" : ""}${row.avgR.toFixed(2)}R`
                        : t("No SL")}
                    </td>
                    <td className="is-num mono">
                      {row.profitFactor === null
                        ? "∞"
                        : row.profitFactor.toFixed(2)}
                    </td>
                    <td
                      className={`is-num mono ${row.netPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
                    >
                      {fmtUsdSigned(row.netPnlUsd)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* R-Multiple Distribution & Time-of-Day Attribution */}
      <div className="jrn-grid-2">
        <section className="jrn-section" data-testid="journal-rdist-card">
          <header className="jrn-section-head">
            <div className="jrn-section-title">
              <h2>
                <BarChart3 size={15} aria-hidden="true" />
                {t("R-multiple distribution")}
              </h2>
            </div>
            <span className="subtle mono">
              {t("Streaks")}: {analytics.summary.longestWinStreak}W /{" "}
              {analytics.summary.longestLossStreak}L
            </span>
          </header>
          <div className="trd-rhist-list">
            {analytics.rHistogram.map((b) => (
              <div key={b.label} className="trd-rhist-row">
                <span className="mono trd-rhist-label">{b.label}</span>
                <div className="trd-rhist-track">
                  <div
                    className={`trd-rhist-fill ${b.netPnlUsd >= 0 ? "is-pos" : "is-neg"}`}
                    style={{
                      width: `${b.count > 0 ? Math.max(8, Math.round((b.count / maxRBinCount) * 100)) : 0}%`,
                    }}
                  />
                </div>
                <span className="mono trd-rhist-val">
                  {b.count} · {fmtCompactCellUsd(b.netPnlUsd)}
                </span>
              </div>
            ))}
          </div>
        </section>

        <section className="jrn-section" data-testid="journal-hour-card">
          <header className="jrn-section-head">
            <div className="jrn-section-title">
              <h2>
                <Clock3 size={15} aria-hidden="true" />
                {t("Time of day (UTC)")}
              </h2>
            </div>
            <span className="subtle mono">
              {activeHoursUtc.length} {t("active hours")}
            </span>
          </header>
          {activeHoursUtc.length === 0 ? (
            <div className="jrn-empty-strip">
              <span>{t("No hourly data yet.")}</span>
            </div>
          ) : (
            <div className="trd-rhist-list">
              {activeHoursUtc.map((h) => (
                <div key={h.hour} className="trd-rhist-row">
                  <span className="mono trd-rhist-label">{h.label}</span>
                  <div className="trd-rhist-track">
                    <div
                      className={`trd-rhist-fill ${h.netPnlUsd >= 0 ? "is-pos" : "is-neg"}`}
                      style={{
                        width: `${Math.max(8, Math.round((Math.abs(h.netPnlUsd) / maxHourAbsPnl) * 100))}%`,
                      }}
                    />
                  </div>
                  <span className="mono trd-rhist-val">
                    {h.trades}T · {fmtCompactCellUsd(h.netPnlUsd)}
                  </span>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>

      {/* Ideas & Playbook + Lessons on the same clean scroll */}
      <JournalIdeasSection
        ideas={ideas}
        lessons={lessons}
        defaultSymbol={defaultSymbol}
        compact
        onChanged={refresh}
        onSendIdeaToTicket={onSendIdeaToTicket}
      />

      {/* Log Trade Modal */}
      {logOpen && (
        <Dialog title={t("Log trade")} onClose={() => setLogOpen(false)} wide>
          <form
            className="trd-upload-modal"
            data-testid="journal-log-modal"
            onSubmit={(e) => void handleCreateManualTrade(e)}
          >
            <div className="trd-upload-grid">
              <label className="trd-upload-field">
                <span>{t("Venue")}</span>
                <select
                  value={logVenue}
                  onChange={(e) => setLogVenue(e.target.value)}
                >
                  <option value="hyperliquid">Hyperliquid</option>
                  <option value="lighter">Lighter</option>
                  <option value="solana">Solana</option>
                  <option value="paper">{t("Paper")}</option>
                </select>
              </label>
              <label className="trd-upload-field">
                <span>{t("Symbol")}</span>
                <input
                  value={logSymbol}
                  onChange={(e) => setLogSymbol(e.target.value)}
                  placeholder="BTC"
                  required
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Side")}</span>
                <select
                  value={logSide}
                  onChange={(e) => setLogSide(e.target.value as "buy" | "sell")}
                >
                  <option value="buy">{t("Buy / Long")}</option>
                  <option value="sell">{t("Sell / Short")}</option>
                </select>
              </label>
              <label className="trd-upload-field">
                <span>{t("Quantity")}</span>
                <input
                  type="number"
                  step="any"
                  value={logQty}
                  onChange={(e) => setLogQty(e.target.value)}
                  required
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Entry price")}</span>
                <input
                  type="number"
                  step="any"
                  value={logEntryPx}
                  onChange={(e) => setLogEntryPx(e.target.value)}
                  required
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Exit price")}</span>
                <input
                  type="number"
                  step="any"
                  value={logExitPx}
                  onChange={(e) => setLogExitPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Stop loss")}</span>
                <input
                  type="number"
                  step="any"
                  value={logStopPx}
                  onChange={(e) => setLogStopPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Take profit")}</span>
                <input
                  type="number"
                  step="any"
                  value={logTargetPx}
                  onChange={(e) => setLogTargetPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Net PnL (USD)")}</span>
                <input
                  type="number"
                  step="any"
                  value={logPnlUsd}
                  placeholder={t("Auto")}
                  onChange={(e) => setLogPnlUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Fee (USD)")}</span>
                <input
                  type="number"
                  step="any"
                  value={logFeeUsd}
                  onChange={(e) => setLogFeeUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>MAE (USD)</span>
                <input
                  type="number"
                  step="any"
                  value={logMaeUsd}
                  onChange={(e) => setLogMaeUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>MFE (USD)</span>
                <input
                  type="number"
                  step="any"
                  value={logMfeUsd}
                  onChange={(e) => setLogMfeUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Setup tag")}</span>
                <input
                  value={logSetup}
                  onChange={(e) => setLogSetup(e.target.value)}
                  placeholder="vwap-breakout"
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Tags")}</span>
                <input
                  value={logTags}
                  onChange={(e) => setLogTags(e.target.value)}
                  placeholder="trend, a-plus"
                />
              </label>
            </div>
            <label className="jrn-field">
              <span>{t("Notes")}</span>
              <input
                value={logNotes}
                onChange={(e) => setLogNotes(e.target.value)}
                placeholder={t("Execution review note")}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Lesson")}</span>
              <input
                value={logLesson}
                onChange={(e) => setLogLesson(e.target.value)}
                placeholder={t("Key takeaway")}
              />
            </label>
            <div className="trd-upload-foot">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setLogOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="trade-mini-btn is-primary"
                disabled={busy}
                data-testid="journal-log-submit"
              >
                {t("Save")}
              </button>
            </div>
          </form>
        </Dialog>
      )}

      {/* Right Slide-Over Closed Trade Review Drawer */}
      {detailEntry && (
        <div
          className="jrn-drawer-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={`${detailEntry.symbol} · ${detailEntry.side}`}
          onClick={(e) => {
            if (e.target === e.currentTarget) setDetailId(null);
          }}
        >
          <form
            className="jrn-drawer-panel"
            data-testid="journal-detail-drawer"
            onPaste={(e) => {
              const imgFiles: File[] = [];
              for (const item of Array.from(e.clipboardData?.items ?? [])) {
                if (item.type.startsWith("image/")) {
                  const f = item.getAsFile();
                  if (f) imgFiles.push(f);
                }
              }
              if (imgFiles.length > 0) {
                const dt = new DataTransfer();
                for (const f of imgFiles) dt.items.add(f);
                void handleAttachScreenshotFiles(dt.files);
              }
            }}
            onSubmit={(e) => void handleSaveDetail(e)}
          >
            <header className="jrn-drawer-head">
              <div className="jrn-drawer-title">
                <MarketAssetIcon
                  symbol={detailEntry.symbol}
                  venue={detailEntry.venue}
                  size={24}
                />
                <h3>
                  {detailEntry.symbol} · {detailEntry.side}
                </h3>
                <span
                  className={`jrn-mode-badge is-${classifyJournalEntryMode(detailEntry)}`}
                >
                  {t(journalModes[classifyJournalEntryMode(detailEntry)])}
                </span>
              </div>
              <button
                type="button"
                className="f-icon-btn"
                aria-label={t("Close")}
                onClick={() => setDetailId(null)}
              >
                <X size={15} aria-hidden="true" />
              </button>
            </header>

            <div className="jrn-drawer-body">
              <div className="jrn-drawer-grid">
                <label className="jrn-field">
                  <span>{t("Outcome")}</span>
                  <select
                    value={dOutcome}
                    onChange={(e) => setDOutcome(e.target.value)}
                  >
                    <option value="CLOSED_WIN">CLOSED_WIN</option>
                    <option value="CLOSED_LOSS">CLOSED_LOSS</option>
                    <option value="CLOSED_FLAT">CLOSED_FLAT</option>
                  </select>
                </label>
                <label className="jrn-field">
                  <span>{t("Quantity")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dQty}
                    onChange={(e) => setDQty(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Entry price")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dEntryPx}
                    onChange={(e) => setDEntryPx(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Exit price")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dExitPx}
                    onChange={(e) => setDExitPx(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Stop loss")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dStopPx}
                    onChange={(e) => setDStopPx(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Take profit")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dTargetPx}
                    onChange={(e) => setDTargetPx(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Net PnL (USD)")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dPnlUsd}
                    onChange={(e) => setDPnlUsd(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Fee (USD)")}</span>
                  <input
                    type="number"
                    step="any"
                    value={dFeeUsd}
                    onChange={(e) => setDFeeUsd(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>MAE (USD)</span>
                  <input
                    type="number"
                    step="any"
                    value={dMaeUsd}
                    onChange={(e) => setDMaeUsd(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>MFE (USD)</span>
                  <input
                    type="number"
                    step="any"
                    value={dMfeUsd}
                    onChange={(e) => setDMfeUsd(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Setup tag")}</span>
                  <input
                    value={dSetupTag}
                    onChange={(e) => setDSetupTag(e.target.value)}
                  />
                </label>
                <label className="jrn-field">
                  <span>{t("Tags")}</span>
                  <input
                    value={dTags}
                    onChange={(e) => setDTags(e.target.value)}
                  />
                </label>
              </div>

              <label className="jrn-field">
                <span>{t("Notes")}</span>
                <textarea
                  rows={3}
                  value={dNotes}
                  onChange={(e) => setDNotes(e.target.value)}
                />
              </label>
              <label className="jrn-field">
                <span>{t("Lesson")}</span>
                <textarea
                  rows={2}
                  value={dLesson}
                  onChange={(e) => setDLesson(e.target.value)}
                />
              </label>

              <div className="trd-journal-shots">
                <div className="trd-journal-shots-head">
                  <span className="subtle">
                    {t("Screenshots")} ({dScreenshots.length}/4)
                  </span>
                  <label className="trade-mini-btn">
                    <Camera size={12} />
                    {t("Attach image")}
                    <input
                      type="file"
                      accept="image/*"
                      multiple
                      hidden
                      onChange={(e) => {
                        const files = e.target.files;
                        void handleAttachScreenshotFiles(files);
                        e.currentTarget.value = "";
                      }}
                    />
                  </label>
                </div>
                {dScreenshots.length > 0 && (
                  <div className="trd-journal-shots-grid">
                    {dScreenshots.map((src, idx) => (
                      <div key={idx} className="trd-journal-shot-item">
                        <img src={src} alt={`Trade chart ${idx + 1}`} />
                        <button
                          type="button"
                          className="f-icon-btn"
                          aria-label={t("Remove")}
                          onClick={() =>
                            setDScreenshots((prev) =>
                              prev.filter((_, i) => i !== idx),
                            )
                          }
                        >
                          <X size={11} />
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>

            <footer className="jrn-drawer-foot">
              <div className="jrn-row-actions">
                {onReplayOnChart && (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    onClick={() => {
                      const target = detailEntry;
                      setDetailId(null);
                      onReplayOnChart(
                        normalizeReplayVenue(target.venue || "", target.symbol),
                        target.symbol,
                        target,
                      );
                    }}
                  >
                    <CandlestickChart size={12} />
                    {t("Replay on chart")}
                  </button>
                )}
                <button
                  type="button"
                  className="trade-mini-btn"
                  data-testid="journal-share-btn"
                  onClick={() => openShareCard(detailEntry)}
                >
                  {t("Share card")}
                </button>
                {confirmDelete ? (
                  <button
                    type="button"
                    className="trade-mini-btn is-danger"
                    data-testid="journal-delete-confirm"
                    disabled={busy}
                    onClick={() => void handleDeleteTrade(detailEntry.id)}
                  >
                    <Trash2 size={12} />
                    {t("Confirm delete")}
                  </button>
                ) : (
                  <button
                    type="button"
                    className="trade-mini-btn"
                    data-testid="journal-delete-btn"
                    onClick={() => setConfirmDelete(true)}
                  >
                    <Trash2 size={12} />
                    {t("Delete")}
                  </button>
                )}
              </div>
              <div className="jrn-row-actions">
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={() => setDetailId(null)}
                >
                  {t("Cancel")}
                </button>
                <button
                  type="submit"
                  className="trade-mini-btn is-primary"
                  disabled={busy}
                  data-testid="journal-detail-save"
                >
                  {t("Save")}
                </button>
              </div>
            </footer>
          </form>
        </div>
      )}

      {/* Share Card PNG Modal */}
      {shareEntry && shareDataUrl && (
        <Dialog
          title={`${t("Share card")} · ${shareEntry.symbol}`}
          onClose={() => setShareEntry(null)}
          wide
        >
          <div className="trd-upload-modal" data-testid="journal-share-modal">
            <img
              src={shareDataUrl}
              alt={`${shareEntry.symbol} share card`}
              className="trd-share-preview"
            />
            <div className="trd-upload-foot">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setShareEntry(null)}
              >
                {t("Close")}
              </button>
              <a
                className="trade-mini-btn is-primary"
                href={shareDataUrl}
                download={`fased-${shareEntry.symbol.toLowerCase()}-${shareEntry.id}.png`}
              >
                <Download size={12} />
                {t("Download PNG")}
              </a>
            </div>
          </div>
        </Dialog>
      )}

      {/* CSV Import Modal */}
      {importOpen && (
        <Dialog
          title={t("Import CSV")}
          onClose={() => setImportOpen(false)}
          wide
        >
          <form
            className="trd-upload-modal"
            data-testid="journal-csv-modal"
            onSubmit={(e) => void handleImportCSV(e)}
          >
            <div className="trd-upload-grid">
              <label className="trd-upload-field">
                <span>{t("Default venue")}</span>
                <select
                  value={importVenue}
                  onChange={(e) => setImportVenue(e.target.value)}
                  data-testid="journal-csv-venue"
                >
                  <option value="hyperliquid">Hyperliquid</option>
                  <option value="lighter">Lighter</option>
                  <option value="solana">Solana</option>
                  <option value="binance">Binance</option>
                  <option value="bybit">Bybit</option>
                  <option value="coinbase">Coinbase</option>
                  <option value="paper">{t("Paper")}</option>
                </select>
              </label>
              <label className="trd-upload-field">
                <span>{t("Default setup")}</span>
                <input
                  value={importSetupTag}
                  onChange={(e) => setImportSetupTag(e.target.value)}
                  placeholder="vwap-breakout"
                  data-testid="journal-csv-setup"
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Tags")}</span>
                <input
                  value={importTags}
                  onChange={(e) => setImportTags(e.target.value)}
                  placeholder="trend, a-plus"
                  data-testid="journal-csv-tags"
                />
              </label>
            </div>

            <div className="trd-upload-dropzone">
              <div className="trd-upload-drop-head">
                <span className="subtle">
                  {t("Supports Hyperliquid Fills CSV and broker trade exports")}
                </span>
                <button
                  type="button"
                  className="trade-mini-btn"
                  onClick={downloadJournalCsvTemplate}
                >
                  <Download size={12} />
                  {t("Template")}
                </button>
              </div>
              <input
                type="file"
                accept=".csv,.txt"
                aria-label={t("Choose CSV file")}
                onChange={(e) =>
                  void handleCsvFileSelected(e.target.files?.[0])
                }
              />
              <textarea
                rows={7}
                aria-label={t("CSV payload")}
                data-testid="journal-csv-payload"
                placeholder={
                  "time,coin,dir,px,sz,closedPnl,fee,setup,tags,notes\n2026-12-01 10:00:00,BTC-USDC,Close Long,48200.5,0.5,420.25,4.10,vwap-breakout,trend,Open drive"
                }
                value={csvText}
                onChange={(e) => setCsvText(e.target.value)}
              />
            </div>

            <div className="trd-upload-foot">
              <button
                type="button"
                className="trade-mini-btn"
                onClick={() => setImportOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="trade-mini-btn is-primary"
                disabled={busy || !csvText.trim()}
                data-testid="journal-csv-submit"
              >
                {busy ? t("Importing...") : t("Import trades")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </div>
  );
}
