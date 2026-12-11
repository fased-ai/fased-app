import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  ArrowLeft,
  ArrowRight,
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
  deleteDeskLesson,
  importDeskJournalCSV,
  listDeskJournal,
  listDeskLessons,
  syncDeskJournal,
  saveDeskLesson,
  type JournalEntry,
  type LessonRecord,
} from "../../quantlab-desk";
import { Dialog } from "../shared";
import {
  buildEquityDrawdownSvg,
  buildMonthCalendar,
  computeTradeJournalAnalytics,
  downloadJournalCsv,
  downloadJournalCsvTemplate,
  formatJournalPrice,
  formatJournalR,
  normalizeJournalEntryOutcome,
  type JournalAttributionDimension,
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
  onReplayOnChart,
}: {
  defaultSymbol?: string;
  startingEquityUsd?: number;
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
  const [symbolFilter, setSymbolFilter] = useState("");
  const [outcomeFilter, setOutcomeFilter] = useState("ALL");
  const [sourceFilter, setSourceFilter] = useState("ALL");
  const [tagFilter, setTagFilter] = useState("");
  const [attrDim, setAttrDim] = useState<JournalAttributionDimension>("setup");
  const [selectedDay, setSelectedDay] = useState<string>("");
  const [calMonthOffset, setCalMonthOffset] = useState(0);

  const [newCategory, setNewCategory] = useState("risk");
  const [newSymbol, setNewSymbol] = useState(defaultSymbol);
  const [newRule, setNewRule] = useState("");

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
      const [jRes, lRes] = await Promise.all([
        listDeskJournal(core, {
          symbol: symbolFilter.trim() || undefined,
          outcome: outcomeFilter === "ALL" ? undefined : outcomeFilter,
          source: sourceFilter === "ALL" ? undefined : sourceFilter,
          tag: tagFilter.trim() || undefined,
          limit: 2500,
        }),
        listDeskLessons(core, 100),
      ]);
      setEntries(jRes.journal ?? []);
      setLessons(lRes.lessons ?? []);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [core, outcomeFilter, sourceFilter, symbolFilter, tagFilter]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const analytics = useMemo(
    () =>
      computeTradeJournalAnalytics(
        entries,
        Date.now(),
        startingEquityUsd && startingEquityUsd > 0 ? startingEquityUsd : 10000,
      ),
    [entries, startingEquityUsd],
  );
  const equitySvg = useMemo(
    () => buildEquityDrawdownSvg(analytics.equityCurve, 560, 176),
    [analytics.equityCurve],
  );
  const calGrid = useMemo(() => {
    const base = new Date();
    return buildMonthCalendar(
      entries,
      base.getUTCFullYear(),
      base.getUTCMonth() + calMonthOffset,
    );
  }, [calMonthOffset, entries]);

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
    if (!selectedDay) return entries;
    return entries.filter((entry) => {
      const ts = entry.closedAt || entry.createdAt || entry.updatedAt || 0;
      if (!ts) return false;
      return new Date(ts).toISOString().slice(0, 10) === selectedDay;
    });
  }, [entries, selectedDay]);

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
        source: "manual",
        venue: logVenue,
        mode: "manual",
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
    const panel = cs.getPropertyValue("--wt-panel").trim() || "Canvas";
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

  async function handleAddLesson(e: React.FormEvent) {
    e.preventDefault();
    if (!newRule.trim()) return;
    setBusy(true);
    setError("");
    try {
      await saveDeskLesson(core, {
        category: newCategory,
        symbol: newSymbol.trim().toUpperCase(),
        rule: newRule.trim(),
      });
      setNewRule("");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleToggleLesson(lesson: LessonRecord) {
    setBusy(true);
    setError("");
    try {
      await saveDeskLesson(core, {
        id: lesson.id,
        category: lesson.category,
        symbol: lesson.symbol,
        rule: lesson.rule,
        sourceTradeId: lesson.sourceTradeId,
        active: !lesson.active,
      });
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleDeleteLesson(id: string) {
    setBusy(true);
    setError("");
    try {
      await deleteDeskLesson(core, id);
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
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

  return (
    <div className="trd-subview" ref={rootRef}>
      <div className="trd-subbar trd-journal-toolbar">
        <div className="trd-field-grid trd-journal-filters">
          <label className="trd-field">
            <span>{t("Symbol")}</span>
            <input
              value={symbolFilter}
              onChange={(e) => setSymbolFilter(e.target.value)}
              placeholder={t("All")}
            />
          </label>
          <label className="trd-field">
            <span>{t("Outcome")}</span>
            <select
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
          </label>
          <label className="trd-field">
            <span>{t("Source")}</span>
            <select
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
          </label>
          <label className="trd-field">
            <span>{t("Tags")}</span>
            <input
              value={tagFilter}
              onChange={(e) => setTagFilter(e.target.value)}
              placeholder={t("Filter tag")}
              data-testid="journal-tag-filter"
            />
          </label>
        </div>

        <div className="trd-toolbar-actions">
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
            disabled={entries.length === 0}
            onClick={() => downloadJournalCsv(entries)}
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

      {/* Journal KPI Summary Strip */}
      <div className="trd-kpi-grid" data-testid="journal-kpi-strip">
        <div className="trd-kpi-tile">
          <span>{t("Net PnL")}</span>
          <strong className={`mono ${netPositive ? "wt-pos" : "wt-neg"}`}>
            {fmtUsdSigned(analytics.summary.netPnlUsd)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Win rate")}</span>
          <strong className="mono">
            {analytics.summary.winRatePct.toFixed(1)}% ({analytics.summary.wins}
            W/
            {analytics.summary.losses}L)
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Profit factor")}</span>
          <strong className="mono">
            {analytics.summary.profitFactor === null
              ? "∞"
              : analytics.summary.profitFactor.toFixed(2)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Expectancy")}</span>
          <strong
            className={`mono ${analytics.summary.expectancyUsd >= 0 ? "wt-pos" : "wt-neg"}`}
          >
            {fmtUsdSigned(analytics.summary.expectancyUsd)} (
            {analytics.summary.rTradeCount > 0
              ? `${analytics.summary.avgR >= 0 ? "+" : ""}${analytics.summary.avgR.toFixed(2)}R`
              : t("No SL")}
            )
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Max drawdown")}</span>
          <strong className="mono wt-neg">
            -{fmtUsdAbs(analytics.summary.maxDrawdownUsd)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Fees")}</span>
          <strong className="mono">
            {fmtUsdAbs(analytics.summary.totalFeesUsd)}
          </strong>
        </div>
        <div className="trd-kpi-tile">
          <span>{t("Avg MAE / MFE")}</span>
          <strong className="mono">
            <span className="wt-neg">
              -{fmtUsdAbs(analytics.summary.avgMaeUsd)}
            </span>{" "}
            /{" "}
            <span className="wt-pos">
              +{fmtUsdAbs(analytics.summary.avgMfeUsd)}
            </span>
          </strong>
        </div>
      </div>

      {/* Equity & Drawdown + Calendar Heatmap */}
      <div className="trd-two-col">
        <section className="trd-card" data-testid="journal-equity-card">
          <header className="trd-card-head">
            <h2>
              <TrendingUp size={15} />
              {t("Equity & drawdown")}
            </h2>
            <span className="subtle mono">
              {analytics.summary.closedCount} {t("closed")}
            </span>
          </header>
          {analytics.equityCurve.length === 0 ? (
            <p className="subtle trd-empty-hint">
              {t("No closed trades in filter yet.")}
            </p>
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
                  fill={netPositive ? "var(--wt-pos)" : "var(--wt-neg)"}
                  fillOpacity={0.14}
                />
                <path
                  d={equitySvg.equityPath}
                  fill="none"
                  stroke={netPositive ? "var(--wt-pos)" : "var(--wt-neg)"}
                  strokeWidth={2}
                />
                <path
                  d={equitySvg.drawdownPath}
                  fill="none"
                  stroke="var(--wt-neg)"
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

        <section className="trd-card" data-testid="journal-calendar-card">
          <header className="trd-card-head">
            <h2>
              <Calendar size={14} />
              {t("Calendar heatmap")}
            </h2>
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
                className="trade-icon-btn"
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
                className="trade-icon-btn"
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

      {/* R-Multiple Distribution & Time-of-Day Attribution */}
      <div className="trd-two-col">
        <section className="trd-card" data-testid="journal-rdist-card">
          <header className="trd-card-head">
            <h2>
              <BarChart3 size={15} />
              {t("R-multiple distribution")}
            </h2>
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

        <section className="trd-card" data-testid="journal-hour-card">
          <header className="trd-card-head">
            <h2>
              <Clock3 size={15} />
              {t("Time of day (UTC)")}
            </h2>
            <span className="subtle mono">
              {activeHoursUtc.length} {t("active hours")}
            </span>
          </header>
          {activeHoursUtc.length === 0 ? (
            <p className="subtle trd-empty-hint">{t("No hourly data yet.")}</p>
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

      {/* Attribution Breakdown */}
      <section className="trd-card" data-testid="journal-attribution-card">
        <header className="trd-card-head">
          <h2>
            <Tag size={15} />
            {t("Attribution")}
          </h2>
          <div
            className="trd-attr-tabs"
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
                className={attrDim === key ? "is-selected" : ""}
                onClick={() => setAttrDim(key)}
              >
                {label}
              </button>
            ))}
          </div>
        </header>
        {attrRows.length === 0 ? (
          <p className="subtle trd-empty-hint">
            {t("No attribution buckets yet.")}
          </p>
        ) : (
          <div className="trd-attr-table-wrap">
            <table className="trd-attr-table">
              <thead>
                <tr>
                  <th>{t("Bucket")}</th>
                  <th>{t("Trades")}</th>
                  <th>{t("Win rate")}</th>
                  <th>{t("Avg R")}</th>
                  <th>{t("Profit factor")}</th>
                  <th>{t("Net PnL")}</th>
                </tr>
              </thead>
              <tbody>
                {attrRows.slice(0, 12).map((row) => (
                  <tr
                    key={row.key}
                    onClick={() => handleSelectAttributionRow(row.key)}
                  >
                    <td className="mono">{row.key}</td>
                    <td className="mono">{row.trades}</td>
                    <td className="mono">{row.winRatePct.toFixed(0)}%</td>
                    <td className="mono">
                      {row.rTradeCount > 0
                        ? `${row.avgR >= 0 ? "+" : ""}${row.avgR.toFixed(2)}R`
                        : t("No SL")}
                    </td>
                    <td className="mono">
                      {row.profitFactor === null
                        ? "∞"
                        : row.profitFactor.toFixed(2)}
                    </td>
                    <td
                      className={`mono ${row.netPnlUsd >= 0 ? "wt-pos" : "wt-neg"}`}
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

      {/* Trade Ledger & Lessons */}
      <div className="trd-two-col">
        <section className="trd-card" data-testid="desk-journal-list">
          <header className="trd-card-head">
            <h2>{t("Trade Journal")}</h2>
            <span className="subtle mono">{visibleEntries.length}</span>
          </header>
          <div className="trd-list">
            {visibleEntries.length === 0 ? (
              <p className="subtle trd-empty-hint">
                {t("No journal entries yet.")}
              </p>
            ) : (
              visibleEntries.map((entry) => {
                const outcomeKind = normalizeJournalEntryOutcome(entry);
                const isEditing = editingId === entry.id;
                return (
                  <div key={entry.id} className="trd-list-row trd-journal-row">
                    <div className="trd-journal-main">
                      <div className="trd-journal-top">
                        <div className="trd-journal-badges">
                          <strong>
                            {entry.symbol} · {entry.side}
                          </strong>
                          <span className="trd-badge">{entry.outcome}</span>
                          {entry.source && (
                            <span className="trd-badge">{entry.source}</span>
                          )}
                          {entry.setupTag && (
                            <span className="trd-badge trd-badge-setup">
                              {entry.setupTag}
                            </span>
                          )}
                        </div>
                        <div className="trd-journal-actions">
                          <span
                            className={`mono ${outcomeKind === "WIN" ? "wt-pos" : outcomeKind === "LOSS" ? "wt-neg" : "subtle"}`}
                          >
                            {fmtUsdSigned(entry.pnlUsd)} (
                            {formatJournalR(entry, t("No SL"))})
                          </span>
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
                      </div>
                      <span className="subtle mono">
                        {entry.venue} · {entry.scriptId} · {entry.mode} ·{" "}
                        {formatJournalPrice(entry.entryPrice)} →{" "}
                        {formatJournalPrice(
                          entry.exitPrice ?? entry.entryPrice,
                        )}{" "}
                        × {entry.quantity.toFixed(4)}
                        {(entry.feeUsd ?? 0) !== 0
                          ? ` · ${t("Fee")} ${fmtUsdSigned(-(entry.feeUsd ?? 0))}`
                          : ""}
                        {(entry.maeUsd ?? 0) > 0 || (entry.mfeUsd ?? 0) > 0
                          ? ` · MAE -${fmtUsdAbs(entry.maeUsd ?? 0)} / MFE +${fmtUsdAbs(entry.mfeUsd ?? 0)}`
                          : ""}
                        {entry.screenshots && entry.screenshots.length > 0
                          ? ` · ${entry.screenshots.length} img`
                          : ""}
                      </span>
                      {(entry.tags ?? []).length > 0 && (
                        <div className="trd-tag-row">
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
                      )}
                      {(entry.notes || entry.lesson || entry.reason) && (
                        <span className="subtle">
                          {entry.notes || entry.lesson || entry.reason}
                        </span>
                      )}

                      {isEditing && (
                        <div className="trd-journal-edit-box">
                          <div className="trd-field-grid">
                            <label className="trd-field">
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
                            <label className="trd-field">
                              <span>{t("Tags")}</span>
                              <input
                                value={editTags}
                                onChange={(e) => setEditTags(e.target.value)}
                                placeholder="trend, a-plus"
                                data-testid="journal-edit-tags"
                              />
                            </label>
                          </div>
                          <label className="trd-field">
                            <span>{t("Notes")}</span>
                            <input
                              value={editNotes}
                              onChange={(e) => setEditNotes(e.target.value)}
                              placeholder={t("Execution review note")}
                              data-testid="journal-edit-notes"
                            />
                          </label>
                          <div className="trd-journal-edit-foot">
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
                      )}
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </section>

        <section className="trd-card" data-testid="desk-lessons-list">
          <header className="trd-card-head">
            <h2>{t("Lessons & Rules")}</h2>
            <span className="subtle mono">{lessons.length}</span>
          </header>

          <form
            className="trd-lesson-form"
            onSubmit={(e) => void handleAddLesson(e)}
          >
            <div className="trd-field-grid">
              <label className="trd-field">
                <span>{t("Category")}</span>
                <select
                  value={newCategory}
                  onChange={(e) => setNewCategory(e.target.value)}
                >
                  <option value="risk">risk</option>
                  <option value="entry">entry</option>
                  <option value="exit">exit</option>
                  <option value="skeptic">skeptic</option>
                  <option value="quant">quant</option>
                  <option value="macro">macro</option>
                </select>
              </label>
              <label className="trd-field">
                <span>{t("Symbol")}</span>
                <input
                  value={newSymbol}
                  onChange={(e) => setNewSymbol(e.target.value)}
                  placeholder="ALL"
                />
              </label>
            </div>
            <label className="trd-field">
              <span>{t("Rule")}</span>
              <input
                value={newRule}
                onChange={(e) => setNewRule(e.target.value)}
                placeholder={t("Do not chase extended breakouts")}
              />
            </label>
            <button
              type="submit"
              className="trade-mini-btn is-primary"
              disabled={busy || !newRule.trim()}
            >
              <Plus size={13} />
              {t("Add lesson")}
            </button>
          </form>

          <div className="trd-list">
            {lessons.map((lesson) => (
              <div key={lesson.id} className="trd-list-row">
                <div className="trd-journal-main">
                  <strong>
                    [{lesson.category}] {lesson.symbol || "ALL"}
                  </strong>
                  <span>{lesson.rule}</span>
                </div>
                <div className="trd-row-actions">
                  <button
                    type="button"
                    className="trade-mini-btn"
                    disabled={busy}
                    onClick={() => void handleToggleLesson(lesson)}
                  >
                    {lesson.active ? t("Active") : t("Paused")}
                  </button>
                  <button
                    type="button"
                    className="trade-icon-btn"
                    aria-label={`${t("Delete")} ${lesson.rule}`}
                    disabled={busy}
                    onClick={() => void handleDeleteLesson(lesson.id)}
                  >
                    <Trash2 size={13} />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </section>
      </div>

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
            <label className="trd-field">
              <span>{t("Notes")}</span>
              <input
                value={logNotes}
                onChange={(e) => setLogNotes(e.target.value)}
                placeholder={t("Execution review note")}
              />
            </label>
            <label className="trd-field">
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

      {detailEntry && (
        <Dialog
          title={`${detailEntry.symbol} · ${detailEntry.side}`}
          onClose={() => setDetailId(null)}
          wide
        >
          <form
            className="trd-upload-modal"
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
            <div className="trd-upload-grid">
              <label className="trd-upload-field">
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
              <label className="trd-upload-field">
                <span>{t("Entry price")}</span>
                <input
                  type="number"
                  step="any"
                  value={dEntryPx}
                  onChange={(e) => setDEntryPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Exit price")}</span>
                <input
                  type="number"
                  step="any"
                  value={dExitPx}
                  onChange={(e) => setDExitPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Stop loss")}</span>
                <input
                  type="number"
                  step="any"
                  value={dStopPx}
                  onChange={(e) => setDStopPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Take profit")}</span>
                <input
                  type="number"
                  step="any"
                  value={dTargetPx}
                  onChange={(e) => setDTargetPx(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Quantity")}</span>
                <input
                  type="number"
                  step="any"
                  value={dQty}
                  onChange={(e) => setDQty(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Net PnL (USD)")}</span>
                <input
                  type="number"
                  step="any"
                  value={dPnlUsd}
                  onChange={(e) => setDPnlUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Fee (USD)")}</span>
                <input
                  type="number"
                  step="any"
                  value={dFeeUsd}
                  onChange={(e) => setDFeeUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>MAE (USD)</span>
                <input
                  type="number"
                  step="any"
                  value={dMaeUsd}
                  onChange={(e) => setDMaeUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>MFE (USD)</span>
                <input
                  type="number"
                  step="any"
                  value={dMfeUsd}
                  onChange={(e) => setDMfeUsd(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Setup tag")}</span>
                <input
                  value={dSetupTag}
                  onChange={(e) => setDSetupTag(e.target.value)}
                />
              </label>
              <label className="trd-upload-field">
                <span>{t("Tags")}</span>
                <input
                  value={dTags}
                  onChange={(e) => setDTags(e.target.value)}
                />
              </label>
            </div>

            <label className="trd-field">
              <span>{t("Notes")}</span>
              <input
                value={dNotes}
                onChange={(e) => setDNotes(e.target.value)}
              />
            </label>
            <label className="trd-field">
              <span>{t("Lesson")}</span>
              <input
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
                        className="trade-icon-btn"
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

            <div className="trd-upload-foot trd-journal-detail-foot">
              <div className="trd-toolbar-actions">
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
              <div className="trd-toolbar-actions">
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
            </div>
          </form>
        </Dialog>
      )}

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
