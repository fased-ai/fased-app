import { useState } from "react";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import { Camera, CandlestickChart, Trash2, X } from "../../icons";
import {
  annotateDeskJournal,
  deleteDeskJournalEntry,
  type JournalEntry,
} from "../../quantlab-desk";

import { MarketAssetIcon } from "../shared/MarketAssetIcon";

import {
  classifyJournalEntryMode,
  journalModes,
} from "./trade-journal-analytics";

const MAX_SCREENSHOT_BYTES = 256 * 1024;
const MAX_SCREENSHOTS_TOTAL_BYTES = 800 * 1024;
function utf8ByteLength(str: string): number {
  return new TextEncoder().encode(str).length;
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

export function JournalEntryDrawer({
  detailEntry,
  busy,
  setBusy,
  setError,
  setNotice,
  setEntries,
  close,
  openShareCard,
  onReplayOnChart,
}: {
  detailEntry: JournalEntry;
  busy: boolean;
  setBusy: (v: boolean) => void;
  setError: (v: string) => void;
  setNotice: (v: string) => void;
  setEntries: (apply: (prev: JournalEntry[]) => JournalEntry[]) => void;
  close: () => void;
  openShareCard: (entry: JournalEntry) => void;
  onReplayOnChart?: (entry: JournalEntry) => void;
}) {
  const core = useCore();
  const manual =
    detailEntry.seat === "USER" &&
    detailEntry.cycleId === detailEntry.id &&
    !detailEntry.ticketId;
  const { t } = useUI();
  const [dSetupTag, setDSetupTag] = useState(detailEntry.setupTag || "");
  const [dTags, setDTags] = useState((detailEntry.tags ?? []).join(", "));
  const [dOutcome, setDOutcome] = useState(detailEntry.outcome || "CLOSED_WIN");
  const [dEntryPx, setDEntryPx] = useState(
    String(detailEntry.entryPrice ?? ""),
  );
  const [dExitPx, setDExitPx] = useState(String(detailEntry.exitPrice ?? ""));
  const [dStopPx, setDStopPx] = useState(
    detailEntry.stopPrice ? String(detailEntry.stopPrice) : "",
  );
  const [dTargetPx, setDTargetPx] = useState(
    detailEntry.targetPrice ? String(detailEntry.targetPrice) : "",
  );
  const [dQty, setDQty] = useState(String(detailEntry.quantity ?? ""));
  const [dFeeUsd, setDFeeUsd] = useState(String(detailEntry.feeUsd ?? 0));
  const [dPnlUsd, setDPnlUsd] = useState(String(detailEntry.pnlUsd ?? 0));
  const [dMaeUsd, setDMaeUsd] = useState(
    detailEntry.maeUsd ? String(detailEntry.maeUsd) : "",
  );
  const [dMfeUsd, setDMfeUsd] = useState(
    detailEntry.mfeUsd ? String(detailEntry.mfeUsd) : "",
  );
  const [dNotes, setDNotes] = useState(detailEntry.notes || "");
  const [dLesson, setDLesson] = useState(detailEntry.lesson || "");
  const [dScreenshots, setDScreenshots] = useState<string[]>(() =>
    Array.isArray(detailEntry.screenshots) ? [...detailEntry.screenshots] : [],
  );
  const [confirmDelete, setConfirmDelete] = useState(false);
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
        ...(manual && {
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
        }),
        notes: dNotes.trim(),
        lesson: dLesson.trim(),
        screenshots: dScreenshots.slice(0, 4),
      });
      setEntries((prev) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      setNotice(t("Saved"));
      close();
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
      close();
      setConfirmDelete(false);
      setNotice(t("Deleted"));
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

  return (
    <div
      className="jrn-drawer-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={`${detailEntry.symbol} · ${detailEntry.side}`}
      onClick={(e) => {
        if (e.target === e.currentTarget) close();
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
            onClick={() => close()}
          >
            <X size={15} aria-hidden="true" />
          </button>
        </header>

        <div className="jrn-drawer-body">
          <div className="jrn-drawer-grid">
            <label className="jrn-field">
              <span>{t("Outcome")}</span>
              <select
                disabled={!manual}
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
                readOnly={!manual}
                type="number"
                step="any"
                value={dQty}
                onChange={(e) => setDQty(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Entry price")}</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dEntryPx}
                onChange={(e) => setDEntryPx(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Exit price")}</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dExitPx}
                onChange={(e) => setDExitPx(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Stop loss")}</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dStopPx}
                onChange={(e) => setDStopPx(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Take profit")}</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dTargetPx}
                onChange={(e) => setDTargetPx(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Net PnL (USD)")}</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dPnlUsd}
                onChange={(e) => setDPnlUsd(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>{t("Fee (USD)")}</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dFeeUsd}
                onChange={(e) => setDFeeUsd(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>MAE (USD)</span>
              <input
                readOnly={!manual}
                type="number"
                step="any"
                value={dMaeUsd}
                onChange={(e) => setDMaeUsd(e.target.value)}
              />
            </label>
            <label className="jrn-field">
              <span>MFE (USD)</span>
              <input
                readOnly={!manual}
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
              <input value={dTags} onChange={(e) => setDTags(e.target.value)} />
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
                  close();
                  onReplayOnChart(target);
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
            {!manual ? null : confirmDelete ? (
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
              onClick={() => close()}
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
  );
}
