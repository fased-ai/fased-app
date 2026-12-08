import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
} from "react";
import {
  ArrowLeftRight,
  Bell,
  BellOff,
  Check,
  ClipboardPaste,
  Copy,
  Crosshair,
  ExternalLink,
  Eye,
  Plus,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Tag,
  Trash2,
  Wallet,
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
import { TokenAvatar } from "./TokenAvatar";
import { WalletOsintPanel, type OsintInspectSeed } from "./WalletOsintPanel";
import {
  formatCompactUsd,
  formatPctChange,
  formatUsdValue,
  shortAddress,
  solscanAddressUrl,
  solscanTokenUrl,
} from "./wallet-helpers";

function watchExplorerUrl(item: WatchedWallet): string {
  if (item.kind === "token") {
    return item.chain === "evm"
      ? `https://etherscan.io/token/${encodeURIComponent(item.address)}`
      : solscanTokenUrl(item.address, "mainnet");
  }
  if (item.chain === "evm") {
    return `https://etherscan.io/address/${encodeURIComponent(item.address)}`;
  }
  if (item.chain === "hyperliquid") {
    return `https://app.hyperliquid.xyz/explorer/address/${encodeURIComponent(item.address)}`;
  }
  return solscanAddressUrl(item.address, "mainnet");
}

const PRESET_WATCH_TAGS = ["Whale", "Smart Money", "Insider", "Dev", "CEX"];

export function WalletWatchPanel({
  core,
  items,
  initialInspect,
  busy,
  t,
  onChanged,
  onClearInitialInspect,
  onSwapTokenMint,
  onTradeTokenMint,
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
  onSwapTokenMint?: (mint: string) => void;
  onTradeTokenMint?: (mint: string, symbol: string) => void;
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
  const [kindFilter, setKindFilter] = useState<"all" | "wallet" | "token">(
    "all",
  );
  const [tagFilter, setTagFilter] = useState<string>("");
  const [addKind, setAddKind] = useState<"wallet" | "token">("wallet");
  const [addChain, setAddChain] = useState<
    "" | "solana" | "evm" | "hyperliquid"
  >("");
  const [addSymbol, setAddSymbol] = useState("");
  const [addTags, setAddTags] = useState<string[]>([]);
  const [editingTagId, setEditingTagId] = useState("");
  const [customTagInput, setCustomTagInput] = useState("");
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

  const availableTags = useMemo(() => {
    const s = new Set<string>();
    for (const it of items) {
      for (const tg of it.tags ?? []) {
        if (tg) s.add(tg);
      }
    }
    return Array.from(s);
  }, [items]);

  const filteredItems = useMemo(() => {
    return items.filter((it) => {
      if (chainFilter !== "all" && it.chain !== chainFilter) return false;
      const isTok = it.kind === "token";
      if (kindFilter === "token" && !isTok) return false;
      if (kindFilter === "wallet" && isTok) return false;
      if (
        tagFilter &&
        !(it.tags ?? []).some(
          (tg) => tg.toLowerCase() === tagFilter.toLowerCase(),
        )
      ) {
        return false;
      }
      return true;
    });
  }, [items, chainFilter, kindFilter, tagFilter]);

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
        chain: addKind === "token" ? "solana" : addChain || undefined,
        kind: addKind,
        symbol: addKind === "token" ? addSymbol.trim() || undefined : undefined,
        address: address.trim(),
        label: label.trim(),
        tags: addTags.length > 0 ? addTags : undefined,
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
      setAddSymbol("");
      setAddTags([]);
      setMinDeltaUsd("0");
      setAddOpen(false);
      onNotice(`${t("Added to Watchlist")}: ${res.item.label}`);
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Could not add address"));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleToggleItemTag(item: WatchedWallet, tag: string) {
    const clean = tag.trim();
    if (!clean) return;
    const current = item.tags ?? [];
    const exists = current.some((x) => x.toLowerCase() === clean.toLowerCase());
    const nextTags = exists
      ? current.filter((x) => x.toLowerCase() !== clean.toLowerCase())
      : [...current, clean];
    try {
      const res = await updateWatchedWallet(core, item.id, { tags: nextTags });
      onChanged(items.map((x) => (x.id === item.id ? res.item : x)));
    } catch (err) {
      onError(err instanceof Error ? err.message : t("Could not update tags"));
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

  const checkingRef = useRef(false);

  async function handleCheckNow(ids?: string[]) {
    if (checkingRef.current) return;
    checkingRef.current = true;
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
      checkingRef.current = false;
      setChecking(false);
    }
  }

  const checkNowRef = useRef(handleCheckNow);
  checkNowRef.current = handleCheckNow;

  useEffect(() => {
    if (autoPollSec <= 0 || items.length === 0) return;
    const timer = window.setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      if (checkingRef.current) return;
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
          <div
            className="f-seg wt-watch-subtabs"
            role="tablist"
            aria-label={t("Watch mode")}
          >
            <button
              type="button"
              role="tab"
              aria-selected={watchMode === "list"}
              className={watchMode === "list" ? "is-selected" : undefined}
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
              className={
                watchMode === "investigate" ? "is-selected" : undefined
              }
              onClick={() => setWatchMode("investigate")}
            >
              {t("Investigate")}
            </button>
          </div>
          {watchMode === "list" && (
            <>
              <select
                className="wt-wallet-select wt-watch-select"
                aria-label={t("Type filter")}
                value={kindFilter}
                onChange={(e) =>
                  setKindFilter(e.target.value as "all" | "wallet" | "token")
                }
              >
                <option value="all">{t("All")}</option>
                <option value="wallet">{t("Wallets")}</option>
                <option value="token">{t("Tokens")}</option>
              </select>
              <select
                className="wt-wallet-select wt-watch-select"
                aria-label={t("Chain filter")}
                value={chainFilter}
                onChange={(e) =>
                  setChainFilter(
                    e.target.value as "all" | "solana" | "evm" | "hyperliquid",
                  )
                }
              >
                <option value="all">{t("All")}</option>
                <option value="solana">Solana</option>
                <option value="evm">EVM</option>
                <option value="hyperliquid">Hyperliquid</option>
              </select>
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
                className="f-icon-btn"
                disabled={busy || checking || items.length === 0}
                aria-label={t("Check Now")}
                data-tooltip={checking ? t("Checking...") : t("Check Now")}
                onClick={() => void handleCheckNow()}
              >
                <RefreshCw
                  size={13}
                  className={checking ? "f-spin" : undefined}
                  aria-hidden="true"
                />
              </button>
              <button
                type="button"
                className="f-icon-btn"
                disabled={busy}
                aria-label={t("Batch Import (.txt)")}
                data-tooltip={t("Batch Import (.txt)")}
                onClick={() => {
                  setBatchSummary("");
                  setBatchOpen(true);
                }}
              >
                <ClipboardPaste size={13} aria-hidden="true" />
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
            </>
          )}
        </div>
      </div>

      {watchMode === "investigate" ? (
        <WalletOsintPanel
          core={core}
          seed={inspectSeed}
          fromWatchlist={openedFromList}
          watchedItems={items}
          t={t}
          onBackToWatchlist={() => {
            setWatchMode("list");
            setOpenedFromList(false);
          }}
          onWatchedUpdated={onChanged}
          onSwapTokenMint={onSwapTokenMint}
          onTradeTokenMint={onTradeTokenMint}
          onError={onError}
          onNotice={onNotice}
        />
      ) : (
        <>
          {availableTags.length > 0 && (
            <div
              className="wt-tag-row"
              role="group"
              aria-label={t("Tag filter")}
            >
              <button
                type="button"
                className="wt-tag-chip"
                aria-pressed={tagFilter === ""}
                onClick={() => setTagFilter("")}
              >
                {t("All tags")}
              </button>
              {availableTags.map((tg) => (
                <button
                  key={tg}
                  type="button"
                  className="wt-tag-chip"
                  aria-pressed={tagFilter === tg}
                  onClick={() => setTagFilter((cur) => (cur === tg ? "" : tg))}
                >
                  {tg}
                </button>
              ))}
            </div>
          )}

          {addOpen && (
            <form
              className="wt-wcard wt-wform"
              onSubmit={(e) => void handleAddSubmit(e)}
            >
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Type")}</span>
                  <select
                    value={addKind}
                    onChange={(e) =>
                      setAddKind(e.target.value as "wallet" | "token")
                    }
                  >
                    <option value="wallet">{t("Wallet")}</option>
                    <option value="token">{t("Token Mint")}</option>
                  </select>
                </label>
                {addKind === "token" ? (
                  <label className="wt-field">
                    <span>{t("Symbol")}</span>
                    <input
                      value={addSymbol}
                      onChange={(e) => setAddSymbol(e.target.value)}
                      placeholder="USDC / WENSAT / BONK"
                    />
                  </label>
                ) : (
                  <label className="wt-field">
                    <span>{t("Chain")}</span>
                    <select
                      value={addChain}
                      onChange={(e) =>
                        setAddChain(
                          e.target.value as
                            "" | "solana" | "evm" | "hyperliquid",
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
                )}
              </div>
              <div className="wt-wform-row2">
                <label className="wt-field">
                  <span>{t("Address")}</span>
                  <input
                    value={address}
                    onChange={(e) => setAddress(e.target.value)}
                    placeholder={
                      addKind === "token"
                        ? "Solana token mint..."
                        : "Solana pubkey or 0x..."
                    }
                    required
                    spellCheck={false}
                  />
                </label>
                <label className="wt-field">
                  <span>{t("Label")}</span>
                  <input
                    value={label}
                    onChange={(e) => setLabel(e.target.value)}
                    placeholder="Whale / Fund / Treasury"
                  />
                </label>
              </div>
              <div className="wt-wform-row2">
                <div className="wt-field">
                  <span>{t("Tags")}</span>
                  <div className="wt-tag-row">
                    {PRESET_WATCH_TAGS.map((tg) => (
                      <button
                        key={tg}
                        type="button"
                        className="wt-tag-chip"
                        aria-pressed={addTags.includes(tg)}
                        onClick={() =>
                          setAddTags((prev) =>
                            prev.includes(tg)
                              ? prev.filter((x) => x !== tg)
                              : [...prev, tg],
                          )
                        }
                      >
                        {tg}
                      </button>
                    ))}
                  </div>
                </div>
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
                    <th>{t("Asset")}</th>
                    <th>{t("Label")}</th>
                    <th>{t("Chain")}</th>
                    <th>{t("Balance")}</th>
                    <th>{t("Track")}</th>
                    <th>{t("Last Signal")}</th>
                    <th>{t("Actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredItems.map((item) => {
                    const isToken = item.kind === "token";
                    return (
                      <tr key={item.id}>
                        <td>
                          <div className="wt-watch-asset-cell">
                            {isToken ? (
                              <TokenAvatar
                                mint={item.address}
                                symbol={item.symbol || item.label}
                                size={24}
                              />
                            ) : (
                              <span className="wt-watch-avatar">
                                <Wallet size={13} aria-hidden="true" />
                              </span>
                            )}
                            <div className="wt-tok-meta">
                              <div className="wt-tok-title">
                                <button
                                  type="button"
                                  className="wt-wlink-btn"
                                  data-tooltip={
                                    isToken
                                      ? t("Inspect Token Bubble Map")
                                      : t("Open Wallet Sleuth")
                                  }
                                  onClick={() => {
                                    setInspectSeed({
                                      address: item.address,
                                      mode: isToken ? "token" : "wallet",
                                      chain: item.chain,
                                      label: item.label,
                                    });
                                    setOpenedFromList(true);
                                    setWatchMode("investigate");
                                  }}
                                >
                                  <strong>{item.label}</strong>
                                </button>
                                {isToken && (
                                  <span className="f-pill">
                                    {item.symbol || t("Token")}
                                  </span>
                                )}
                                {isToken && item.verified === true && (
                                  <span
                                    className="wt-tok-status-ok"
                                    data-tooltip={t("Verified token")}
                                    aria-label={t("Verified token")}
                                  >
                                    <ShieldCheck size={12} aria-hidden="true" />
                                  </span>
                                )}
                                {isToken &&
                                  (item.isSus || item.verified === false) && (
                                    <span
                                      className="wt-tok-warn"
                                      data-tooltip={
                                        item.isSus
                                          ? t("Flagged token")
                                          : t("Unverified token")
                                      }
                                      aria-label={
                                        item.isSus
                                          ? t("Flagged token")
                                          : t("Unverified token")
                                      }
                                    >
                                      <ShieldAlert
                                        size={12}
                                        aria-hidden="true"
                                      />
                                    </span>
                                  )}
                              </div>
                              <div className="wt-addr-actions-inline">
                                <button
                                  type="button"
                                  className="wt-waddr-btn f-mono"
                                  data-tooltip={item.address}
                                  onClick={() => void handleCopy(item)}
                                >
                                  <span>
                                    {shortAddress(item.address, 6, 4)}
                                  </span>
                                  {copiedId === item.id ? (
                                    <Check size={11} aria-hidden="true" />
                                  ) : (
                                    <Copy size={11} aria-hidden="true" />
                                  )}
                                </button>
                                <a
                                  href={watchExplorerUrl(item)}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="wt-waddr-btn"
                                  data-tooltip={t("Open in explorer")}
                                  aria-label={`${t("Open in explorer")} ${item.label}`}
                                >
                                  <ExternalLink size={11} aria-hidden="true" />
                                </a>
                              </div>
                            </div>
                          </div>
                        </td>
                        <td>
                          <div className="wt-tag-row">
                            {(item.tags ?? []).map((tg) => (
                              <button
                                key={tg}
                                type="button"
                                className="wt-tag-chip is-active"
                                data-tooltip={t("Remove tag")}
                                onClick={() =>
                                  void handleToggleItemTag(item, tg)
                                }
                              >
                                <span>{tg}</span>
                              </button>
                            ))}
                            {editingTagId === item.id ? (
                              <input
                                type="text"
                                className="wt-rename-input"
                                placeholder="Whale"
                                aria-label={t("Add tag")}
                                value={customTagInput}
                                onChange={(e) =>
                                  setCustomTagInput(e.target.value)
                                }
                                onKeyDown={(e) => {
                                  if (e.key === "Enter") {
                                    e.preventDefault();
                                    void handleToggleItemTag(
                                      item,
                                      customTagInput,
                                    );
                                    setCustomTagInput("");
                                    setEditingTagId("");
                                  } else if (e.key === "Escape") {
                                    setCustomTagInput("");
                                    setEditingTagId("");
                                  }
                                }}
                                autoFocus
                              />
                            ) : (
                              <button
                                type="button"
                                className="wt-tag-chip"
                                aria-label={`${t("Tag")} ${item.label}`}
                                data-tooltip={t("Add tag")}
                                onClick={() => {
                                  setCustomTagInput("");
                                  setEditingTagId(item.id);
                                }}
                              >
                                <Tag size={10} aria-hidden="true" />
                              </button>
                            )}
                          </div>
                        </td>
                        <td>
                          <span className="f-pill f-mono">
                            {isToken
                              ? "TOKEN"
                              : item.chain === "evm"
                                ? "EVM"
                                : item.chain === "hyperliquid"
                                  ? "HL"
                                  : "SOL"}
                          </span>
                        </td>
                        <td className="f-mono">
                          {isToken ? (
                            item.priceUsd && item.priceUsd > 0 ? (
                              <div>
                                <span>{formatUsdValue(item.priceUsd)}</span>
                                {item.change24hPct !== undefined &&
                                  item.change24hPct !== null && (
                                    <span
                                      className={`wt-tok-chg ${item.change24hPct >= 0 ? "is-up" : "is-down"}`}
                                      style={{ marginLeft: 6 }}
                                    >
                                      {formatPctChange(item.change24hPct)}
                                    </span>
                                  )}
                                {(item.marketCapUsd || item.liquidityUsd) && (
                                  <div className="wt-tok-sub">
                                    {[
                                      item.marketCapUsd
                                        ? `MCap ${formatCompactUsd(item.marketCapUsd)}`
                                        : "",
                                      item.liquidityUsd
                                        ? `Liq ${formatCompactUsd(item.liquidityUsd)}`
                                        : "",
                                    ]
                                      .filter(Boolean)
                                      .join(" · ")}
                                  </div>
                                )}
                              </div>
                            ) : (
                              item.symbol || "SPL"
                            )
                          ) : item.lastBalanceNative ? (
                            `${item.lastBalanceNative} ${item.chain === "evm" ? "ETH" : item.chain === "hyperliquid" ? "USDC" : "SOL"}${item.lastBalanceUsd && item.chain !== "hyperliquid" ? ` · ${formatUsdValue(item.lastBalanceUsd)}` : ""}`
                          ) : (
                            "—"
                          )}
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
                              data-tooltip={
                                isToken
                                  ? t("Inspect Token Bubble Map")
                                  : t("Wallet Sleuth")
                              }
                              onClick={() => {
                                setInspectSeed({
                                  address: item.address,
                                  mode: isToken ? "token" : "wallet",
                                  chain: item.chain,
                                  label: item.label,
                                });
                                setOpenedFromList(true);
                                setWatchMode("investigate");
                              }}
                            >
                              <Crosshair size={13} aria-hidden="true" />
                            </button>
                            {isToken && onSwapTokenMint && (
                              <button
                                type="button"
                                className="f-icon-btn"
                                aria-label={`${t("Swap")} ${item.label}`}
                                data-tooltip={t("Swap")}
                                onClick={() => onSwapTokenMint(item.address)}
                              >
                                <ArrowLeftRight size={13} aria-hidden="true" />
                              </button>
                            )}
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
                              data-tooltip={
                                isToken
                                  ? t("Token concentration alert preset")
                                  : t("Whale copy-alert preset")
                              }
                              onClick={() =>
                                handoffTaskDraftToTasks(
                                  isToken
                                    ? {
                                        name: `${t("Token Alert")} · ${item.label}`,
                                        goalDomain: "monitoring",
                                        goalObjective: `Monitor SPL token ${item.symbol || item.label} (${item.address}) top-10 holder concentration shifts and insider cluster spikes (>2%)`,
                                        scheduleKind: "event",
                                        eventFilter: "wallet.watch.token_shift",
                                      }
                                    : {
                                        name: `${t("Whale Alert")} · ${item.label}`,
                                        goalDomain: "monitoring",
                                        goalObjective: `Copy-watch ${item.chain.toUpperCase()} wallet ${item.address} (${item.label}) for >= 1 SOL swaps or transfers and alert immediately`,
                                        scheduleKind: "event",
                                        eventFilter: "wallet.watch.activity",
                                      },
                                )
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
                    );
                  })}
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
