import { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  Database,
  Download,
  RefreshCw,
  Trash2,
  Upload,
  Wrench,
} from "../icons";
import { useCore } from "../core";
import { useUI } from "../ui-preferences";
import {
  deleteStoredSeries,
  downloadStorageExport,
  fetchMarketSyncStatus,
  fetchStorageInventory,
  repairStorageGaps,
  scanStorageGaps,
  triggerMarketSync,
  venueDisplayName,
  type GapScanResult,
  type MarketSyncStatus,
  type StorageInventory,
  type StoredSeriesSummary,
} from "../market-data";
import { notifyDataPluginsChanged } from "../data-plugins";
import { HistoricalUploadModal } from "./trade/HistoricalUploadModal";

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes >= 1024 * 1024 * 1024) {
    return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
  }
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
  }
  if (bytes >= 1024) {
    return `${(bytes / 1024).toFixed(1)} KB`;
  }
  return `${Math.round(bytes)} B`;
}

function formatDateShort(tsSec?: number): string {
  if (!tsSec || tsSec <= 0) return "—";
  return new Date(tsSec * 1000).toISOString().slice(0, 16).replace("T", " ");
}

const DEFAULT_VENUES = [
  "hyperliquid",
  "lighter",
  "solana",
  "binance",
  "okx",
  "coinbase",
  "bybit",
  "kraken",
  "deribit",
  "yahoo",
  "custom",
] as const;

export function DataStoragePanel() {
  const { t } = useUI();
  const core = useCore();

  const [inventory, setInventory] = useState<StorageInventory | null>(null);
  const [syncStatus, setSyncStatus] = useState<MarketSyncStatus | null>(null);
  const [gapScan, setGapScan] = useState<GapScanResult | null>(null);
  const [selectedVenue, setSelectedVenue] = useState<string>("all");
  const [busy, setBusy] = useState(false);
  const [repairBusy, setRepairBusy] = useState(false);
  const [exportingKey, setExportingKey] = useState("");
  const [uploadVenue, setUploadVenue] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    if (core.mode !== "ready") return;
    setError("");
    try {
      const [inv, st] = await Promise.all([
        fetchStorageInventory(core),
        fetchMarketSyncStatus(core),
      ]);
      setInventory(inv);
      setSyncStatus(st);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to load storage status"),
      );
    }
  }, [core, t]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  // Gently poll sync status while a background watchlist/deep sync is running.
  useEffect(() => {
    if (core.mode !== "ready") return;
    if (!syncStatus?.running && (syncStatus?.queuedCount ?? 0) === 0) return;
    const timer = window.setInterval(() => {
      void fetchMarketSyncStatus(core)
        .then((next) => {
          setSyncStatus(next);
          if (!next.running && next.queuedCount === 0) {
            void fetchStorageInventory(core)
              .then(setInventory)
              .catch(() => {});
          }
        })
        .catch(() => {});
    }, 2500);
    return () => window.clearInterval(timer);
  }, [core, syncStatus?.running, syncStatus?.queuedCount]);

  const venueTabs = useMemo(() => {
    const present = new Set<string>();
    for (const v of inventory?.byVenue ?? []) {
      present.add(v.venue);
    }
    const ordered: string[] = [];
    for (const v of DEFAULT_VENUES) {
      if (present.has(v)) ordered.push(v);
    }
    for (const v of present) {
      if (!ordered.includes(v)) ordered.push(v);
    }
    return ordered;
  }, [inventory?.byVenue]);

  const filteredSeries = useMemo(() => {
    const list = inventory?.series ?? [];
    if (selectedVenue === "all") return list;
    return list.filter((s) => s.venue === selectedVenue);
  }, [inventory?.series, selectedVenue]);

  const gapBySeriesKey = useMemo(() => {
    const m = new Map<string, { missingBars: number; gapCount: number }>();
    for (const r of gapScan?.reports ?? []) {
      m.set(`${r.venue}|${r.symbol}|${r.interval}`, {
        missingBars: r.missingBars,
        gapCount: r.gaps.length,
      });
    }
    return m;
  }, [gapScan]);

  async function handleScanGaps(venue?: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await scanStorageGaps(
        core,
        venue && venue !== "all" ? { venue } : {},
      );
      setGapScan(res);
      setNotice(
        res.totalGaps === 0
          ? `${t("No gaps detected")} (${res.scannedSeries} ${t("series")})`
          : `${res.totalGaps} ${t("gaps found")} (${res.totalMissingBars.toLocaleString()} ${t("missing bars")})`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Gap scan failed"));
    } finally {
      setBusy(false);
    }
  }

  async function handleRepairGaps(target?: {
    venue?: string;
    symbol?: string;
    interval?: string;
  }) {
    setRepairBusy(true);
    setError("");
    setNotice("");
    try {
      const req = target
        ? target
        : selectedVenue !== "all"
          ? { venue: selectedVenue }
          : {};
      const res = await repairStorageGaps(core, req);
      setNotice(
        res.gapsFilled > 0
          ? `${t("Repaired")} ${res.gapsFilled} ${t("gaps")} (+${res.barsInserted.toLocaleString()} ${t("bars")})`
          : res.errors && res.errors.length > 0
            ? res.errors[0]
            : t("No missing bars to fill"),
      );
      await loadAll();
      if (gapScan) {
        const refreshed = await scanStorageGaps(
          core,
          selectedVenue !== "all" ? { venue: selectedVenue } : {},
        );
        setGapScan(refreshed);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Gap repair failed"));
    } finally {
      setRepairBusy(false);
    }
  }

  async function handleExport(params: {
    venue: string;
    symbol?: string;
    interval?: string;
    format: "csv" | "json" | "zip";
  }) {
    const key = `${params.venue}:${params.symbol ?? "*"}:${params.interval ?? "*"}:${params.format}`;
    setExportingKey(key);
    setError("");
    setNotice("");
    try {
      const res = await downloadStorageExport(core, params);
      setNotice(
        `${t("Downloaded")} ${res.filename} (${formatBytes(res.bytes)})`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Export failed"));
    } finally {
      setExportingKey("");
    }
  }

  async function handleDeleteSeries(ser: StoredSeriesSummary) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await deleteStoredSeries(
        core,
        ser.venue,
        ser.symbol,
        ser.interval,
      );
      setNotice(
        `${t("Removed")} ${ser.symbol} (${ser.interval}) · ${res.barsDeleted} ${t("bars")}`,
      );
      notifyDataPluginsChanged();
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Remove failed"));
    } finally {
      setBusy(false);
    }
  }

  async function handleSyncWatchlists(include1mOverride?: boolean) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await triggerMarketSync(core, {
        mode: "watchlist",
        venue: selectedVenue !== "all" ? selectedVenue : undefined,
        include1m: include1mOverride,
      });
      setSyncStatus(res.status);
      setNotice(
        res.queued > 0
          ? `${t("Queued")} ${res.queued} ${t("symbols for sync")}`
          : t("Watchlist sync up to date"),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Sync failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="data-storage-panel" data-testid="data-storage-panel">
      <div className="data-storage-kpis" data-testid="data-storage-kpis">
        <div className="data-storage-kpi">
          <span className="subtle">{t("Archive Size")}</span>
          <strong className="mono">
            {formatBytes(inventory?.totalDiskBytes ?? 0)}
          </strong>
        </div>
        <div className="data-storage-kpi">
          <span className="subtle">{t("Stored Bars")}</span>
          <strong className="mono">
            {(inventory?.totalBars ?? 0).toLocaleString()}
          </strong>
        </div>
        <div className="data-storage-kpi">
          <span className="subtle">{t("Series")}</span>
          <strong className="mono">
            {(inventory?.totalSeries ?? 0).toLocaleString()}
          </strong>
        </div>
        <div className="data-storage-kpi">
          <span className="subtle">{t("Exchanges")}</span>
          <strong className="mono">{inventory?.byVenue.length ?? 0}</strong>
        </div>
        <div className="data-storage-kpi">
          <span className="subtle">{t("Watchlist Sync")}</span>
          <strong className="mono">
            {syncStatus?.running
              ? `${syncStatus.activeVenue}:${syncStatus.activeSymbol} ${syncStatus.activeInterval ?? ""}`
              : (syncStatus?.queuedCount ?? 0) > 0
                ? `${syncStatus?.queuedCount} ${t("queued")}`
                : t("Idle")}
          </strong>
        </div>
      </div>

      <div className="settings-modal-row data-storage-toolbar">
        <div
          className="data-storage-venue-tabs"
          role="tablist"
          aria-label={t("Exchanges")}
        >
          <button
            type="button"
            role="tab"
            className={`data-storage-vtab${selectedVenue === "all" ? " is-active" : ""}`}
            aria-selected={selectedVenue === "all"}
            data-testid="storage-venue-tab-all"
            onClick={() => setSelectedVenue("all")}
          >
            {t("All")}
          </button>
          {venueTabs.map((v) => {
            const summary = inventory?.byVenue.find((x) => x.venue === v);
            return (
              <button
                key={v}
                type="button"
                role="tab"
                className={`data-storage-vtab${selectedVenue === v ? " is-active" : ""}`}
                aria-selected={selectedVenue === v}
                data-testid={`storage-venue-tab-${v}`}
                onClick={() => setSelectedVenue(v)}
              >
                <span>{venueDisplayName(v)}</span>
                {summary ? (
                  <span className="data-storage-vcount mono">
                    {summary.seriesCount}
                  </span>
                ) : null}
              </button>
            );
          })}
        </div>

        <div className="agent-actions">
          <label className="data-storage-check">
            <input
              type="checkbox"
              checked={Boolean(syncStatus?.include1m)}
              disabled={busy}
              onChange={(e) => void handleSyncWatchlists(e.target.checked)}
            />
            <span>{t("Include 1m")}</span>
          </label>
          <button
            type="button"
            className="secondary"
            disabled={busy || repairBusy}
            data-testid="storage-sync-watchlists-btn"
            onClick={() => void handleSyncWatchlists()}
          >
            <RefreshCw
              size={13}
              className={syncStatus?.running ? "spin" : ""}
            />
            <span>{t("Sync Watchlists")}</span>
          </button>
          <button
            type="button"
            className="secondary"
            disabled={busy || repairBusy}
            data-testid="storage-scan-gaps-btn"
            onClick={() => void handleScanGaps(selectedVenue)}
          >
            <AlertTriangle size={13} aria-hidden="true" />
            <span>{t("Scan Gaps")}</span>
          </button>
          <button
            type="button"
            className="secondary"
            disabled={busy || repairBusy}
            data-testid="storage-repair-gaps-btn"
            onClick={() => void handleRepairGaps()}
          >
            <Wrench size={13} aria-hidden="true" />
            <span>{repairBusy ? t("Repairing…") : t("Repair Missing")}</span>
          </button>
          {selectedVenue !== "all" && (
            <button
              type="button"
              className="secondary"
              disabled={busy || exportingKey !== ""}
              data-testid={`storage-export-zip-${selectedVenue}`}
              onClick={() =>
                void handleExport({ venue: selectedVenue, format: "zip" })
              }
            >
              <Download size={13} aria-hidden="true" />
              <span>{t("Download ZIP")}</span>
            </button>
          )}
          <button
            type="button"
            className="primary"
            data-testid="data-hub-upload-csv-btn"
            onClick={() =>
              setUploadVenue(
                selectedVenue === "all" ? "hyperliquid" : selectedVenue,
              )
            }
          >
            <Upload size={13} aria-hidden="true" />
            <span>{t("Upload History")}</span>
          </button>
        </div>
      </div>

      {error && <p role="alert">{error}</p>}
      {notice && (
        <p className="subtle" role="status" data-testid="storage-status-notice">
          {notice}
        </p>
      )}

      <div
        className="settings-modal-card data-storage-table-card"
        data-testid="data-hub-custom-feeds"
      >
        {filteredSeries.length === 0 ? (
          <div className="settings-modal-row">
            <span className="subtle">
              <Database size={13} aria-hidden="true" />{" "}
              {t(
                "No cached historical series yet. Start feeds, sync Watchlists, or upload CSV / JSON history into any exchange.",
              )}
            </span>
          </div>
        ) : (
          <div className="data-storage-table-wrap">
            <table className="data-storage-table">
              <thead>
                <tr>
                  <th>{t("Exchange")}</th>
                  <th>{t("Symbol")}</th>
                  <th>{t("Interval")}</th>
                  <th className="num">{t("Bars")}</th>
                  <th>{t("Coverage (UTC)")}</th>
                  <th>{t("Integrity")}</th>
                  <th className="num">{t("Actions")}</th>
                </tr>
              </thead>
              <tbody>
                {filteredSeries.map((ser) => {
                  const sk = `${ser.venue}|${ser.symbol}|${ser.interval}`;
                  const gapInfo = gapBySeriesKey.get(sk);
                  const displaySym = ser.symbol.startsWith("mint:")
                    ? `${ser.symbol.slice(5, 11)}…${ser.symbol.slice(-4)}`
                    : ser.symbol;
                  return (
                    <tr
                      key={sk}
                      data-testid={`storage-series-row-${ser.venue}-${ser.symbol}-${ser.interval}`}
                    >
                      <td>
                        <span className="data-storage-venue-tag">
                          {venueDisplayName(ser.venue)}
                        </span>
                      </td>
                      <td className="mono" title={ser.symbol}>
                        <strong>{displaySym}</strong>
                      </td>
                      <td className="mono">{ser.interval}</td>
                      <td className="mono num">
                        {ser.barCount.toLocaleString()}
                      </td>
                      <td className="mono subtle">
                        {`${formatDateShort(ser.firstTime)} → ${formatDateShort(ser.lastTime)}`}
                      </td>
                      <td>
                        {gapInfo ? (
                          <span className="data-storage-gap-warn mono">
                            <AlertTriangle size={11} aria-hidden="true" />
                            <span>{`${gapInfo.gapCount} (${gapInfo.missingBars})`}</span>
                          </span>
                        ) : gapScan ? (
                          <span className="data-storage-gap-ok">
                            <CheckCircle2 size={11} aria-hidden="true" />
                            <span>{t("Clean")}</span>
                          </span>
                        ) : (
                          <span className="subtle">—</span>
                        )}
                      </td>
                      <td className="num">
                        <div className="data-storage-row-actions">
                          {gapInfo && (
                            <button
                              type="button"
                              className="trade-mini-btn"
                              disabled={repairBusy}
                              onClick={() =>
                                void handleRepairGaps({
                                  venue: ser.venue,
                                  symbol: ser.symbol,
                                  interval: ser.interval,
                                })
                              }
                            >
                              {t("Repair")}
                            </button>
                          )}
                          <button
                            type="button"
                            className="trade-mini-btn"
                            disabled={exportingKey !== ""}
                            data-testid={`storage-export-csv-${ser.symbol}-${ser.interval}`}
                            onClick={() =>
                              void handleExport({
                                venue: ser.venue,
                                symbol: ser.symbol,
                                interval: ser.interval,
                                format: "csv",
                              })
                            }
                          >
                            CSV
                          </button>
                          <button
                            type="button"
                            className="trade-mini-btn"
                            disabled={exportingKey !== ""}
                            onClick={() =>
                              void handleExport({
                                venue: ser.venue,
                                symbol: ser.symbol,
                                interval: ser.interval,
                                format: "json",
                              })
                            }
                          >
                            JSON
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn"
                            disabled={busy}
                            aria-label={`${t("Remove")} ${ser.symbol} ${ser.interval}`}
                            data-testid={`data-hub-delete-feed-${ser.symbol}`}
                            onClick={() => void handleDeleteSeries(ser)}
                          >
                            <Trash2 size={12} aria-hidden="true" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {uploadVenue && (
        <HistoricalUploadModal
          initialVenue={uploadVenue}
          initialSymbol="BTC"
          initialInterval="1h"
          onClose={() => setUploadVenue(null)}
          onUploaded={() => {
            setUploadVenue(null);
            notifyDataPluginsChanged();
            void loadAll();
          }}
        />
      )}
    </div>
  );
}
