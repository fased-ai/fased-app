import { useMemo, useState } from "react";
import { Dialog } from "../shared";
import { useCore } from "../../core";
import { useUI } from "../../ui-preferences";
import {
  ALL_CHART_VENUES,
  CHART_INTERVALS,
  formatMarketPrice,
  venueDisplayName,
} from "../../market-data";
import {
  buildCanonicalCsvTemplate,
  historyChunkSize,
  parseHistoricalUploadText,
  uploadCandlesChunked,
} from "./historical-upload";

export function HistoricalUploadModal({
  initialVenue,
  initialSymbol,
  initialInterval,
  onClose,
  onUploaded,
}: {
  initialVenue: string;
  initialSymbol: string;
  initialInterval: string;
  onClose: () => void;
  onUploaded: (target: {
    venue: string;
    symbol: string;
    interval: string;
    barCount: number;
  }) => void;
}) {
  const { t } = useUI();
  const core = useCore();
  const [venue, setVenue] = useState(
    initialVenue.trim().toLowerCase() || "custom",
  );
  const [symbol, setSymbol] = useState(initialSymbol.trim() || "BTC");
  const [interval, setInterval] = useState(initialInterval.trim() || "1h");
  const [mergeMode, setMergeMode] = useState<"fill_missing" | "overwrite">(
    "fill_missing",
  );
  const [rawText, setRawText] = useState("");
  const [busy, setBusy] = useState(false);
  const [progress, setProgress] = useState<{
    done: number;
    total: number;
  } | null>(null);
  const [error, setError] = useState("");

  const parsed = useMemo(
    () => (rawText.trim() ? parseHistoricalUploadText(rawText) : null),
    [rawText],
  );

  async function handleFileChange(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setError("");
    const text = await file.text();
    setRawText(text);
  }

  function handleDownloadTemplate() {
    const csv = buildCanonicalCsvTemplate(symbol);
    const blob = new Blob([csv], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `${(symbol.trim() || "ohlcv").replace(/[^a-zA-Z0-9_-]/g, "_")}-template.csv`;
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (core.mode !== "ready") {
      setError(t("Offline"));
      return;
    }
    if (!parsed || parsed.error || parsed.candles.length === 0) {
      setError(
        parsed?.error || t("Paste or drop OHLCV CSV, JSON, or NDJSON data"),
      );
      return;
    }
    setBusy(true);
    setError("");
    setProgress({ done: 0, total: parsed.candles.length });
    try {
      const sum = await uploadCandlesChunked(core, {
        venue,
        symbol: symbol.trim(),
        interval,
        mergeMode,
        candles: parsed.candles,
        onProgress: (done, total) => setProgress({ done, total }),
      });
      onUploaded({
        venue: sum.venue || venue,
        symbol: sum.symbol || symbol.trim(),
        interval: sum.interval || interval,
        barCount: parsed.candles.length,
      });
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Upload failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={t("Upload historical data")} onClose={onClose} wide>
      <form
        className="trd-upload-modal"
        data-testid="historical-upload-modal"
        onSubmit={(e) => void handleSubmit(e)}
      >
        <div className="trd-upload-grid">
          <label className="wt-field">
            <span>{t("Venue")}</span>
            <select
              value={venue}
              onChange={(e) => setVenue(e.target.value)}
              data-testid="upload-venue-select"
            >
              {ALL_CHART_VENUES.map((v) => (
                <option key={v} value={v}>
                  {venueDisplayName(v)}
                </option>
              ))}
            </select>
          </label>
          <label className="wt-field">
            <span>{t("Symbol")}</span>
            <input
              value={symbol}
              onChange={(e) => setSymbol(e.target.value)}
              placeholder="BTC / XYZ100 / So111..."
              data-testid="upload-symbol-input"
              required
            />
          </label>
          <label className="wt-field">
            <span>{t("Interval")}</span>
            <select
              value={interval}
              onChange={(e) => setInterval(e.target.value)}
              data-testid="upload-interval-select"
            >
              {CHART_INTERVALS.map((iv) => (
                <option key={iv} value={iv}>
                  {iv}
                </option>
              ))}
            </select>
          </label>
          <label className="wt-field">
            <span>{t("Merge mode")}</span>
            <select
              value={mergeMode}
              onChange={(e) =>
                setMergeMode(
                  e.target.value === "overwrite" ? "overwrite" : "fill_missing",
                )
              }
              data-testid="upload-merge-mode-select"
            >
              <option value="fill_missing">
                {t("Fill missing only (keep existing)")}
              </option>
              <option value="overwrite">
                {t("Overwrite overlapping bars")}
              </option>
            </select>
          </label>
        </div>

        <div className="trd-upload-dropzone">
          <div className="trd-upload-drop-head">
            <span className="subtle">
              {t("Formats: CSV (Standard / Exchange / Yahoo), JSON, or NDJSON")}
            </span>
            <button
              type="button"
              className="trade-mini-btn"
              onClick={handleDownloadTemplate}
            >
              {t("Download CSV template")}
            </button>
          </div>
          <input
            type="file"
            accept=".csv,.json,.jsonl,.ndjson,.txt"
            aria-label={t("Choose OHLCV file")}
            onChange={(e) => void handleFileChange(e)}
          />
          <textarea
            rows={6}
            className="mono"
            aria-label={t("Historical OHLCV payload")}
            data-testid="upload-payload-input"
            placeholder={
              "time,open,high,low,close,volume\n2026-01-01T00:00:00Z,94000,94500,93800,94250,120"
            }
            value={rawText}
            onChange={(e) => {
              setError("");
              setRawText(e.target.value);
            }}
          />
        </div>

        {parsed && (
          <div
            className="trd-upload-preview mono"
            data-testid="upload-preview-summary"
          >
            {parsed.error ? (
              <span className="wt-neg">{parsed.error}</span>
            ) : (
              <>
                <span className="wt-pos">
                  {`${parsed.candles.length} ${t("bars")} (${parsed.format.toUpperCase()})`}
                </span>
                <span className="subtle">
                  {Math.ceil(parsed.candles.length / historyChunkSize)}{" "}
                  {t("chunks")} ·{" "}
                  {Math.ceil((parsed.candles.length * 512) / 1024)} KiB{" "}
                  {t("estimated before database overhead")} ·{" "}
                  {parsed.skippedRows} {t("skipped rows")}
                </span>
                {parsed.firstTime && parsed.lastTime && (
                  <span className="subtle">
                    {`${new Date(parsed.firstTime * 1000).toISOString().slice(0, 10)} → ${new Date(parsed.lastTime * 1000).toISOString().slice(0, 10)}`}
                  </span>
                )}
                {parsed.candles.length > 0 && (
                  <span className="subtle">
                    {`${t("Last")} ${formatMarketPrice(parsed.candles[parsed.candles.length - 1].close)}`}
                  </span>
                )}
              </>
            )}
          </div>
        )}

        {progress && (busy || !!error) && (
          <div className="trd-upload-progress mono">
            {`${progress.done} / ${progress.total} ${t("bars")}`}
          </div>
        )}

        {error &&
          mergeMode === "fill_missing" &&
          progress &&
          progress.done > 0 && (
            <p>
              {t(
                "Retry this upload to fill missing bars. Confirmed rows are preserved.",
              )}
            </p>
          )}
        {error && <p className="trade-pane-error">{error}</p>}

        <div className="trd-upload-foot">
          <button type="button" className="trade-mini-btn" onClick={onClose}>
            {t("Cancel")}
          </button>
          <button
            type="submit"
            className="wt-btn-rose-sm"
            data-testid="upload-submit-btn"
            disabled={busy || !parsed || Boolean(parsed.error)}
          >
            {busy ? t("Uploading...") : t("Upload to SQLite")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
