import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
} from "react";
import {
  Bell,
  BellOff,
  Check,
  ClipboardPaste,
  Copy,
  Crosshair,
  Eye,
  Plus,
  RefreshCw,
  Trash2,
  Zap,
} from "../../icons";
import { handoffTaskDraftToTasks } from "../../tasks";
import {
  addWatchedWallet,
  batchImportWatchedWallets,
  checkWatchedWallets,
  deleteWatchedWallet,
  updateWatchedWallet,
  type CoreRequestOnly,
  type WatchedWallet,
} from "../../wallets";
import { Dialog } from "../shared";
import { WalletOsintPanel, type OsintInspectSeed } from "./WalletOsintPanel";
import { formatUsdValue, shortAddress } from "./wallet-helpers";

export function WalletWatchPanel({
  core,
  items,
  initialInspect,
  busy,
  t,
  onChanged,
  onClearInitialInspect,
  onError,
  onNotice,
}: {
  core: CoreRequestOnly;
  items: WatchedWallet[];
  initialInspect?: OsintInspectSeed | null;
  busy: boolean;
  t: (key: string) => string;
  onChanged: (next: WatchedWallet[]) => void;
  onClearInitialInspect?: () => void;
  onError: (msg: string) => void;
  onNotice: (msg: string) => void;
}) {
  const [watchMode, setWatchMode] = useState<"list" | "investigate">(
    initialInspect ? "investigate" : "list",
  );
  const [inspectSeed, setInspectSeed] = useState<OsintInspectSeed | null>(
    initialInspect ?? null,
  );
  const [openedFromList, setOpenedFromList] = useState(false);

  useEffect(() => {
    if (!initialInspect) return;
    setInspectSeed(initialInspect);
    setOpenedFromList(false);
    setWatchMode("investigate");
  }, [initialInspect]);
  const [chainFilter, setChainFilter] = useState<
    "all" | "solana" | "evm" | "hyperliquid"
  >("all");
  const [addChain, setAddChain] = useState<
    "" | "solana" | "evm" | "hyperliquid"
  >("");
  const [autoPollSec, setAutoPollSec] = useState<0 | 60 | 300>(0);
  const [addOpen, setAddOpen] = useState(false);
  const [batchOpen, setBatchOpen] = useState(false);
  const [checking, setChecking] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [copiedId, setCopiedId] = useState("");

  // Single add form state
  const [address, setAddress] = useState("");
  const [label, setLabel] = useState("");
  const [minDeltaUsd, setMinDeltaUsd] = useState("0");
  const [watchAssets, setWatchAssets] = useState(true);
  const [watchSend, setWatchSend] = useState(true);
  const [watchReceive, setWatchReceive] = useState(true);
  const [watchActivity, setWatchActivity] = useState(true);
  const [alertsEnabled, setAlertsEnabled] = useState(true);

  // Batch import state
  const [batchText, setBatchText] = useState("");
  const [batchChain, setBatchChain] = useState<
    "" | "solana" | "evm" | "hyperliquid"
  >("");
  const [batchSummary, setBatchSummary] = useState("");

  const filteredItems = useMemo(() => {
    if (chainFilter === "all") return items;
    return items.filter((it) => it.chain === chainFilter);
  }, [items, chainFilter]);

  const parsedPreviewCount = useMemo(
    () =>
      batchText
        .split("\n")
        .map((l) => l.trim())
        .filter((l) => l && !l.startsWith("#") && !l.startsWith("//")).length,
    [batchText],
  );

  async function handleAddSubmit(e: FormEvent) {
    e.preventDefault();
    onError("");
    setSubmitting(true);
    try {
      const res = await addWatchedWallet(core, {
        chain: addChain || undefined,
        address: address.trim(),
        label: label.trim(),
        watchAssets,
        watchSend,
        watchReceive,
        watchActivity,
        minDeltaUsd: Math.max(0, Number(minDeltaUsd) || 0),
        alertsEnabled,
      });
      onChanged([res.item, ...items]);
      setAddress("");
      setLabel("");
      setMinDeltaUsd("0");
      setAddOpen(false);
      onNotice(`${t("Added to Watchlist")}: ${res.item.label}`);
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Could not add address"));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleFileUpload(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    try {
      const text = await file.text();
      setBatchText((prev) => (prev.trim() ? `${prev.trim()}\n${text}` : text));
    } catch {
      onError(t("Could not read file"));
    } finally {
      e.target.value = "";
    }
  }

  async function handleBatchSubmit(e: FormEvent) {
    e.preventDefault();
    onError("");
    setBatchSummary("");
    setSubmitting(true);
    try {
      const res = await batchImportWatchedWallets(core, {
        rawText: batchText,
        defaultChain: batchChain,
        watchAssets: true,
        watchSend: true,
        watchReceive: true,
        watchActivity: true,
        alertsEnabled: true,
      });
      onChanged(res.items ?? []);
      const msg = `${res.added} ${t("added")} · ${res.skipped} ${t("skipped")}${res.errors?.length ? ` · ${res.errors.length} ${t("invalid")}` : ""}`;
      setBatchSummary(msg);
      if (res.added > 0) {
        onNotice(`${t("Watchlist batch imported")}: ${msg}`);
        setBatchText("");
        setBatchOpen(false);
      }
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Batch import failed"));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleToggleFlag(
    item: WatchedWallet,
    key:
      | "watchAssets"
      | "watchSend"
      | "watchReceive"
      | "watchActivity"
      | "alertsEnabled",
  ) {
    onError("");
    try {
      const res = await updateWatchedWallet(core, item.id, {
        [key]: !item[key],
      });
      onChanged(items.map((x) => (x.id === item.id ? res.item : x)));
    } catch (err) {
      onError(
        err instanceof Error ? err.message : t("Could not update watch rule"),
      );
    }
  }

  async function handleDelete(item: WatchedWallet) {
    onError("");
    try {
      await deleteWatchedWallet(core, item.id);
      onChanged(items.filter((x) => x.id !== item.id));
      onNotice(`${t("Removed from Watchlist")}: ${item.label}`);
    } catch (err) {
      onError(
        err instanceof Error ? err.message : t("Could not remove address"),
      );
    }
  }

  async function handleCheckNow(ids?: string[]) {
    onError("");
    setChecking(true);
    try {
      const res = await checkWatchedWallets(core, ids);
      onChanged(res.items ?? items);
      if (res.events.length > 0) {
        onNotice(
          `${res.events.length} ${t("new activity events detected across")} ${res.checked} ${t("watched addresses")}`,
        );
      } else {
        onNotice(`${t("Checked")} ${res.checked} ${t("watched addresses")}`);
      }
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Watchlist check failed"));
    } finally {
      setChecking(false);
    }
  }

  const checkNowRef = useRef(handleCheckNow);
  checkNowRef.current = handleCheckNow;

  useEffect(() => {
    if (autoPollSec <= 0 || items.length === 0) return;
    const timer = window.setInterval(() => {
      void checkNowRef.current();
    }, autoPollSec * 1000);
    return () => window.clearInterval(timer);
  }, [autoPollSec, items.length]);

  async function handleCopy(item: WatchedWallet) {
    try {
      await navigator.clipboard.writeText(item.address);
      setCopiedId(item.id);
      window.setTimeout(() => {
        setCopiedId((cur) => (cur === item.id ? "" : cur));
      }, 1200);
    } catch {
      // ignore clipboard restrictions
    }
  }

  return (
    <div className="wt-watch-panel">
      <div className="wt-wcard wt-watch-toolbar">
        <div className="wt-watch-toolbar-left">
          <div className="f-seg" role="tablist" aria-label={t("Watch mode")}>
            <button
              type="button"
              role="tab"
              aria-selected={watchMode === "list"}
              onClick={() => {
                setWatchMode("list");
                onClearInitialInspect?.();
              }}
            >
              {t("Watchlist")}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={watchMode === "investigate"}
              onClick={() => setWatchMode("investigate")}
            >
              {t("Investigate")}
            </button>
          </div>
          {watchMode === "list" && (
            <>
              <div className="wt-wcard-title">
                <Eye size={15} aria-hidden="true" />
                <h2>{t("On-Chain Watchlist")}</h2>
                <span className="f-pill f-mono">{items.length}</span>
              </div>
              <div
                className="f-seg"
                role="group"
                aria-label={t("Chain filter")}
              >
                {(
                  [
                    { id: "all", label: t("All") },
                    { id: "solana", label: "Solana" },
                    { id: "evm", label: "EVM" },
                    { id: "hyperliquid", label: "Hyperliquid" },
                  ] as const
                ).map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    aria-pressed={chainFilter === opt.id}
                    onClick={() => setChainFilter(opt.id)}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>
            </>
          )}
        </div>

        {watchMode === "list" && (
          <div className="wt-whero-actions">
            <div className="wt-autopoll-wrap">
              <select
                aria-label={t("Auto-check cadence")}
                value={String(autoPollSec)}
                onChange={(e) =>
                  setAutoPollSec(Number(e.target.value) as 0 | 60 | 300)
                }
              >
                <option value="0">{t("Auto: Off")}</option>
                <option value="60">{t("Auto: 1m")}</option>
                <option value="300">{t("Auto: 5m")}</option>
              </select>
            </div>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy || checking || items.length === 0}
              onClick={() => void handleCheckNow()}
            >
              <RefreshCw
                size={13}
                className={checking ? "f-spin" : undefined}
                aria-hidden="true"
              />
              <span>{checking ? t("Checking...") : t("Check Now")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() => {
                setBatchSummary("");
                setBatchOpen(true);
              }}
            >
              <ClipboardPaste size={13} aria-hidden="true" />
              <span>{t("Batch Import (.txt)")}</span>
            </button>
            <button
              type="button"
              className="wt-btn-rose-sm"
              disabled={busy}
              onClick={() => setAddOpen((v) => !v)}
            >
              <Plus size={13} aria-hidden="true" />
              <span>{t("Add Address")}</span>
            </button>
          </div>
        )}
      </div>

      {watchMode === "investigate" ? (
        <WalletOsintPanel
          core={core}
          seed={inspectSeed}
          fromWatchlist={openedFromList}
          t={t}
          onBackToWatchlist={() => {
            setWatchMode("list");
            setOpenedFromList(false);
          }}
          onWatchedUpdated={onChanged}
          onError={onError}
          onNotice={onNotice}
        />
      ) : (
        <>
          {addOpen && (
            <form
              className="wt-wcard wt-wform"
              onSubmit={(e) => void handleAddSubmit(e)}
            >
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Chain")}</span>
                  <select
                    value={addChain}
                    onChange={(e) =>
                      setAddChain(
                        e.target.value as "" | "solana" | "evm" | "hyperliquid",
                      )
                    }
                  >
                    <option value="">
                      {t("Auto-detect (Solana / 0x EVM)")}
                    </option>
                    <option value="solana">Solana</option>
                    <option value="evm">EVM</option>
                    <option value="hyperliquid">
                      Hyperliquid (0x · Zero RPC)
                    </option>
                  </select>
                </label>
                <label className="wt-field">
                  <span>{t("Address")}</span>
                  <input
                    value={address}
                    onChange={(e) => setAddress(e.target.value)}
                    placeholder="Solana pubkey or 0x..."
                    required
                    spellCheck={false}
                  />
                </label>
              </div>
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Label")}</span>
                  <input
                    value={label}
                    onChange={(e) => setLabel(e.target.value)}
                    placeholder="Whale / Fund / Treasury"
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Min alert delta ($)")}</span>
                  <input
                    type="number"
                    min="0"
                    step="any"
                    value={minDeltaUsd}
                    onChange={(e) => setMinDeltaUsd(e.target.value)}
                  />
                </label>
              </div>
              <div className="wt-watch-flags-row">
                <div className="wt-preset-chips">
                  <button
                    type="button"
                    aria-pressed={watchAssets}
                    onClick={() => setWatchAssets((v) => !v)}
                  >
                    {t("Assets")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={watchSend}
                    onClick={() => setWatchSend((v) => !v)}
                  >
                    {t("Send")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={watchReceive}
                    onClick={() => setWatchReceive((v) => !v)}
                  >
                    {t("Receive")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={watchActivity}
                    onClick={() => setWatchActivity((v) => !v)}
                  >
                    {t("Activity")}
                  </button>
                  <button
                    type="button"
                    aria-pressed={alertsEnabled}
                    onClick={() => setAlertsEnabled((v) => !v)}
                  >
                    {t("Alerts")}
                  </button>
                </div>
                <div className="wt-whero-actions">
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => setAddOpen(false)}
                  >
                    {t("Cancel")}
                  </button>
                  <button
                    type="submit"
                    className="wt-btn-rose-sm"
                    disabled={submitting || !address.trim()}
                  >
                    {t("Add to Watchlist")}
                  </button>
                </div>
              </div>
            </form>
          )}

          {filteredItems.length === 0 ? (
            <div className="wt-wpanel wt-wempty-hero">
              <Eye size={24} aria-hidden="true" />
              <h3>{t("No watched addresses yet")}</h3>
              <button
                type="button"
                className="wt-btn-rose-sm"
                onClick={() => setBatchOpen(true)}
              >
                <ClipboardPaste size={13} aria-hidden="true" />
                <span>{t("Batch Import (.txt)")}</span>
              </button>
            </div>
          ) : (
            <div className="wt-wpanel wt-watch-table-wrap">
              <table className="wt-wtable">
                <thead>
                  <tr>
                    <th>{t("Wallet")}</th>
                    <th>{t("Chain")}</th>
                    <th>{t("Balance")}</th>
                    <th>{t("Track")}</th>
                    <th>{t("Last Signal")}</th>
                    <th>{t("Actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredItems.map((item) => (
                    <tr key={item.id}>
                      <td>
                        <div className="wt-tok-meta">
                          <button
                            type="button"
                            className="wt-wlink-btn"
                            data-tooltip={t("Open Wallet Sleuth")}
                            onClick={() => {
                              setInspectSeed({
                                address: item.address,
                                mode: "wallet",
                                chain: item.chain,
                                label: item.label,
                              });
                              setOpenedFromList(true);
                              setWatchMode("investigate");
                            }}
                          >
                            <strong>{item.label}</strong>
                          </button>
                          <button
                            type="button"
                            className="wt-waddr-btn f-mono"
                            data-tooltip={item.address}
                            onClick={() => void handleCopy(item)}
                          >
                            <span>{shortAddress(item.address, 6, 4)}</span>
                            {copiedId === item.id ? (
                              <Check size={11} aria-hidden="true" />
                            ) : (
                              <Copy size={11} aria-hidden="true" />
                            )}
                          </button>
                        </div>
                      </td>
                      <td>
                        <span className="f-pill f-mono">
                          {item.chain === "evm"
                            ? "EVM"
                            : item.chain === "hyperliquid"
                              ? "HL"
                              : "SOL"}
                        </span>
                      </td>
                      <td className="f-mono">
                        {item.lastBalanceNative
                          ? `${item.lastBalanceNative} ${item.chain === "evm" ? "ETH" : item.chain === "hyperliquid" ? "USDC" : "SOL"}${item.lastBalanceUsd && item.chain !== "hyperliquid" ? ` · ${formatUsdValue(item.lastBalanceUsd)}` : ""}`
                          : "—"}
                      </td>
                      <td>
                        <div className="wt-preset-chips">
                          {(
                            [
                              { key: "watchAssets", label: t("Assets") },
                              { key: "watchSend", label: t("Send") },
                              { key: "watchReceive", label: t("Receive") },
                              { key: "watchActivity", label: t("Activity") },
                            ] as const
                          ).map((flag) => (
                            <button
                              key={flag.key}
                              type="button"
                              aria-pressed={item[flag.key]}
                              onClick={() =>
                                void handleToggleFlag(item, flag.key)
                              }
                            >
                              {flag.label}
                            </button>
                          ))}
                        </div>
                      </td>
                      <td>
                        <span className="wt-wmeta-note">
                          {item.lastEventSummary || t("Monitoring")}
                        </span>
                      </td>
                      <td>
                        <div className="wt-whero-actions">
                          <button
                            type="button"
                            className="f-icon-btn"
                            aria-label={`${t("Sleuth")} ${item.label}`}
                            data-tooltip={t("Wallet Sleuth")}
                            onClick={() => {
                              setInspectSeed({
                                address: item.address,
                                mode: "wallet",
                                chain: item.chain,
                                label: item.label,
                              });
                              setOpenedFromList(true);
                              setWatchMode("investigate");
                            }}
                          >
                            <Crosshair size={13} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn"
                            aria-pressed={item.alertsEnabled}
                            aria-label={
                              item.alertsEnabled
                                ? t("Mute alerts")
                                : t("Enable alerts")
                            }
                            data-tooltip={
                              item.alertsEnabled
                                ? t("Alerts On")
                                : t("Alerts Muted")
                            }
                            onClick={() =>
                              void handleToggleFlag(item, "alertsEnabled")
                            }
                          >
                            {item.alertsEnabled ? (
                              <Bell size={13} aria-hidden="true" />
                            ) : (
                              <BellOff size={13} aria-hidden="true" />
                            )}
                          </button>
                          <button
                            type="button"
                            className="wt-btn-soft"
                            data-tooltip={t("Automate reaction in Tasks")}
                            onClick={() =>
                              handoffTaskDraftToTasks({
                                name: `${t("Watch Alert")} · ${item.label}`,
                                goalDomain: "monitoring",
                                goalObjective: `Monitor ${item.chain.toUpperCase()} address ${item.address} (${item.label}) for balance/transfer events and react when triggered`,
                                scheduleKind: "event",
                                eventFilter: "wallet.watch.activity",
                              })
                            }
                          >
                            <Zap size={12} aria-hidden="true" />
                            <span>{t("Automate")}</span>
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn is-danger"
                            aria-label={t("Remove watched address")}
                            data-tooltip={t("Remove")}
                            data-tooltip-align="right"
                            onClick={() => void handleDelete(item)}
                          >
                            <Trash2 size={13} aria-hidden="true" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}

      {batchOpen && (
        <Dialog
          title={t("Batch Import Watchlist (.txt)")}
          onClose={() => setBatchOpen(false)}
          wide
        >
          <form
            className="wt-form-stack"
            onSubmit={(e) => void handleBatchSubmit(e)}
          >
            <div className="wt-wform-row2">
              <label className="wt-field">
                <span>{t("Upload .txt / .csv")}</span>
                <input
                  type="file"
                  accept=".txt,.csv,text/plain"
                  onChange={(e) => void handleFileUpload(e)}
                />
              </label>
              <label className="wt-field">
                <span>{t("Fallback chain (optional)")}</span>
                <select
                  value={batchChain}
                  onChange={(e) =>
                    setBatchChain(
                      e.target.value as "" | "solana" | "evm" | "hyperliquid",
                    )
                  }
                >
                  <option value="">{t("Auto-detect (Solana / 0x EVM)")}</option>
                  <option value="solana">Solana</option>
                  <option value="evm">EVM</option>
                  <option value="hyperliquid">Hyperliquid</option>
                </select>
              </label>
            </div>
            <label className="wt-field">
              <div className="wt-field-head">
                <span>{t("Addresses (one per line)")}</span>
                <span className="wt-wmeta-note f-mono">
                  {`${parsedPreviewCount} ${t("lines")}`}
                </span>
              </div>
              <textarea
                rows={7}
                value={batchText}
                onChange={(e) => setBatchText(e.target.value)}
                placeholder={
                  "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp, Whale 1\n0x1111111111111111111111111111111111111111 # Treasury"
                }
                spellCheck={false}
                required
              />
            </label>
            {batchSummary && <div className="wt-notice-ok">{batchSummary}</div>}
            <div className="wt-whero-actions">
              <button
                type="button"
                className="wt-btn-soft"
                onClick={() => setBatchOpen(false)}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="wt-btn-rose-sm"
                disabled={submitting || !batchText.trim()}
              >
                {submitting ? t("Importing...") : t("Import Addresses")}
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </div>
  );
}
