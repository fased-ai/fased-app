import { useEffect, useState } from "react";
import { useCore } from "../../core";
import {
  ArrowRight,
  Check,
  ExternalLink,
  KeyRound,
  RefreshCw,
  Shield,
  ShieldCheck,
  Wallet,
  X,
  Zap,
} from "../../icons";
import type { PredictionMarket } from "../../news";
import {
  approvePolymarketContracts,
  cancelPolymarketOrder,
  derivePolymarketL2Creds,
  fetchPolymarketBook,
  fetchPolymarketL2Status,
  fetchPolymarketOrders,
  fetchPolymarketReadiness,
  fetchPolymarketWalletConfig,
  savePolymarketWalletConfig,
  submitPolymarketOrder,
  syncPolymarketOrders,
  type PolymarketBookResponse,
  type PolymarketL2Status,
  type PolymarketOrderRecord,
  type PolymarketPolygonReadiness,
} from "../../predictions";
import { useUI } from "../../ui-preferences";
import { useWorkspace } from "../../workspace";
import { StepUpModal } from "../wallets/StepUpModal";
import { useWalletStepUp } from "../wallets/useWalletStepUp";

export function PolymarketTradeModal({
  market,
  initialOutcome = "YES",
  onClose,
  onAutomate,
}: {
  market: PredictionMarket | null;
  initialOutcome?: "YES" | "NO";
  onClose: () => void;
  onAutomate?: (market: PredictionMarket) => void;
}) {
  const core = useCore();
  const { t } = useUI();
  const { navigate } = useWorkspace();
  const [loading, setLoading] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [data, setData] = useState<PolymarketBookResponse | null>(null);
  const [orders, setOrders] = useState<PolymarketOrderRecord[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const stepUp = useWalletStepUp({
    core,
    setBusy: setSubmitting,
    setError,
    t,
  });

  const [execMode, setExecMode] = useState<"paper" | "live">("paper");
  const [outcome, setOutcome] = useState<"YES" | "NO">("YES");
  const [side, setSide] = useState<"buy" | "sell">("buy");
  const [notionalUsd, setNotionalUsd] = useState("50");
  const [limitPrice, setLimitPrice] = useState("");
  const [walletId, setWalletId] = useState("");
  const [l2Status, setL2Status] = useState<PolymarketL2Status | null>(null);
  const [readiness, setReadiness] = useState<PolymarketPolygonReadiness | null>(
    null,
  );
  const [loadingReadiness, setLoadingReadiness] = useState(false);
  const [approving, setApproving] = useState(false);
  const [derivingL2, setDerivingL2] = useState(false);
  const [syncingOrders, setSyncingOrders] = useState(false);
  const [cancellingId, setCancellingId] = useState("");
  const [sigType, setSigType] = useState<0 | 1 | 2>(0);
  const [funderAddress, setFunderAddress] = useState("");
  const [savingConfig, setSavingConfig] = useState(false);

  useEffect(() => {
    if (!market) return;
    let cancelled = false;
    setLoading(true);
    setError("");
    setNotice("");
    setExecMode("paper");
    setOutcome(initialOutcome);
    setSide("buy");
    setNotionalUsd("50");
    setLimitPrice("");

    Promise.all([
      fetchPolymarketBook(core, market.id, market.slug),
      fetchPolymarketOrders(core, market.id, 10),
    ])
      .then(([bookRes, ordRes]) => {
        if (cancelled) return;
        setData(bookRes);
        setOrders(ordRes.orders ?? []);
        const firstWallet = bookRes.evmWallets?.find((w) => !w.frozen);
        setWalletId(firstWallet?.id ?? "");
      })
      .catch((err) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : String(err));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [core, market, initialOutcome]);

  const isNegRisk = Boolean(data?.book?.negRisk);

  useEffect(() => {
    if (!market || execMode !== "live" || !walletId) {
      setL2Status(null);
      setReadiness(null);
      setLoadingReadiness(false);
      return;
    }
    let cancelled = false;
    setLoadingReadiness(true);
    Promise.all([
      fetchPolymarketL2Status(core, walletId, "polygon").catch(() => null),
      fetchPolymarketReadiness(core, walletId, "polygon", isNegRisk).catch(
        () => null,
      ),
      fetchPolymarketWalletConfig(core, walletId).catch(() => null),
    ])
      .then(([l2Res, readyRes, cfgRes]) => {
        if (cancelled) return;
        setL2Status(l2Res?.status ?? null);
        setReadiness(readyRes?.readiness ?? null);
        if (cfgRes?.config) {
          setSigType(cfgRes.config.signatureType);
          setFunderAddress(cfgRes.config.funderAddress ?? "");
        } else {
          setSigType(0);
          setFunderAddress("");
        }
      })
      .finally(() => {
        if (!cancelled) setLoadingReadiness(false);
      });
    return () => {
      cancelled = true;
    };
  }, [core, execMode, isNegRisk, market, walletId]);

  if (!market) return null;

  const book = data?.book;
  const audit = data?.ruleAudit;
  const wallets = data?.evmWallets ?? [];

  const defaultPx =
    outcome === "YES"
      ? side === "buy"
        ? (book?.yesBestAsk ?? market.yesProb)
        : (book?.yesBestBid ?? market.yesProb)
      : side === "buy"
        ? (book?.noBestAsk ?? market.noProb)
        : (book?.noBestBid ?? market.noProb);

  async function handleSaveWalletMode(
    nextSigType: 0 | 1 | 2,
    nextFunder: string,
  ) {
    if (!walletId) return;
    setSavingConfig(true);
    setError("");
    setNotice("");
    try {
      const saved = await savePolymarketWalletConfig(core, {
        walletId,
        signatureType: nextSigType,
        funderAddress: nextSigType === 0 ? "" : nextFunder.trim(),
      });
      setSigType(saved.config.signatureType);
      setFunderAddress(saved.config.funderAddress ?? "");
      setNotice(t("Wallet mode saved"));
      const r = await fetchPolymarketReadiness(
        core,
        walletId,
        "polygon",
        Boolean(book?.negRisk),
        true,
      ).catch(() => null);
      if (r?.readiness) setReadiness(r.readiness);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSavingConfig(false);
    }
  }

  function handleFundPolygon() {
    const dest =
      (sigType > 0 && funderAddress.trim()) ||
      readiness?.funderAddress ||
      readiness?.address ||
      wallets.find((w) => w.id === walletId)?.address ||
      "";
    const qs = new URLSearchParams({ bridge: "polygon" });
    if (dest) qs.set("dest", dest);
    onClose();
    navigate(`wallets/solana?${qs.toString()}`);
  }

  async function handleRefreshReadiness() {
    if (!walletId) return;
    setLoadingReadiness(true);
    setError("");
    try {
      const res = await fetchPolymarketReadiness(
        core,
        walletId,
        "polygon",
        Boolean(book?.negRisk),
        true,
      );
      setReadiness(res.readiness ?? null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoadingReadiness(false);
    }
  }

  async function handleApproveContracts() {
    if (!walletId) {
      setError(t("Select an EVM trading wallet for live execution."));
      return;
    }
    setApproving(true);
    setError("");
    setNotice("");
    try {
      await stepUp.runWithStepUp(
        "polymarket-approve",
        walletId,
        async (token) => {
          const res = await approvePolymarketContracts(
            core,
            {
              walletId,
              network: "polygon",
              includeNegRisk: true,
            },
            token,
          );
          setReadiness(res.readiness ?? null);
          setNotice(
            `${t("Polygon approvals submitted")}: ${res.approval.submitted} (${res.approval.skipped})`,
          );
        },
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setApproving(false);
    }
  }

  async function handleDeriveL2() {
    if (!walletId) {
      setError(t("Select an EVM trading wallet for live execution."));
      return;
    }
    setDerivingL2(true);
    setError("");
    setNotice("");
    try {
      await stepUp.runWithStepUp("evm-sign", walletId, async (token) => {
        const res = await derivePolymarketL2Creds(
          core,
          walletId,
          "polygon",
          token,
        );
        setL2Status(res.status);
        setNotice(t("CLOB Key Ready"));
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setDerivingL2(false);
    }
  }

  async function handleSyncOrders() {
    if (!walletId) return;
    setSyncingOrders(true);
    setError("");
    try {
      const res = await syncPolymarketOrders(core, walletId, "polygon");
      const targetId = book?.marketId || market?.id;
      const filtered = targetId
        ? (res.orders ?? []).filter((o) => o.marketId === targetId)
        : (res.orders ?? []);
      setOrders(filtered);
      setNotice(
        `${t("Open orders synced")}: ${res.sync.openCount} (${res.sync.updatedCount})`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSyncingOrders(false);
    }
  }

  async function handleCancelOrder(ord: PolymarketOrderRecord) {
    setCancellingId(ord.id);
    setError("");
    setNotice("");
    try {
      const applyCancel = (updated: PolymarketOrderRecord) => {
        setOrders((prev) =>
          prev.map((item) => (item.id === updated.id ? updated : item)),
        );
        setNotice(t("Order cancelled"));
      };
      if (ord.executionMode === "live") {
        await stepUp.runWithStepUp(
          "polymarket-order",
          ord.walletId || walletId || "*",
          async (token) => {
            const res = await cancelPolymarketOrder(core, ord.id, token);
            applyCancel(res.order);
          },
        );
      } else {
        const res = await cancelPolymarketOrder(core, ord.id);
        applyCancel(res.order);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setCancellingId("");
    }
  }

  async function handleSubmit() {
    if (!market) return;
    const amt = Number(notionalUsd);
    if (!Number.isFinite(amt) || amt <= 0) {
      setError(t("Enter a positive USD amount."));
      return;
    }
    const px = limitPrice.trim() ? Number(limitPrice) : undefined;
    setSubmitting(true);
    setError("");
    setNotice("");
    try {
      const payload = {
        marketId: book?.marketId || market.id,
        slug: book?.slug || market.slug,
        question: book?.question || market.question,
        outcome,
        side,
        notionalUsd: amt,
        limitPrice: px,
        executionMode: execMode,
        walletId: execMode === "live" ? walletId : undefined,
        network: "polygon" as const,
        signatureType: execMode === "live" ? sigType : undefined,
        funderAddress:
          execMode === "live" && sigType > 0 && funderAddress.trim()
            ? funderAddress.trim()
            : undefined,
      };
      if (execMode === "live") {
        if (!walletId) {
          setError(t("Select an EVM trading wallet for live execution."));
          return;
        }
        await stepUp.runWithStepUp("evm-sign", walletId, async (token) => {
          const res = await submitPolymarketOrder(core, payload, token);
          setNotice(
            `${res.order.side.toUpperCase()} ${res.order.outcome} $${res.order.notionalUsd.toFixed(2)} @ ${res.order.limitPrice.toFixed(2)} (${res.order.status})`,
          );
          const [refreshed, readyRes] = await Promise.all([
            fetchPolymarketOrders(core, payload.marketId, 10),
            fetchPolymarketReadiness(
              core,
              walletId,
              "polygon",
              Boolean(book?.negRisk),
              true,
            ).catch(() => null),
          ]);
          setOrders(refreshed.orders ?? []);
          if (readyRes?.readiness) setReadiness(readyRes.readiness);
        });
      } else {
        const res = await submitPolymarketOrder(core, payload);
        setNotice(
          `${res.order.side.toUpperCase()} ${res.order.outcome} $${res.order.notionalUsd.toFixed(2)} @ ${res.order.limitPrice.toFixed(2)} (${res.order.status})`,
        );
        const refreshed = await fetchPolymarketOrders(
          core,
          payload.marketId,
          10,
        );
        setOrders(refreshed.orders ?? []);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div
      className="nws-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={t("Polymarket CLOB Order")}
      onClick={onClose}
    >
      <div
        className="f-panel nws-poly-modal"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="nws-poly-head">
          <div className="nws-poly-title-col">
            <strong>{book?.question || market.question}</strong>
            <div className="nws-poly-sub f-mono">
              <span>Polymarket CLOB V2</span>
              {book && (
                <>
                  <span>
                    YES {(book.yesBestBid * 100).toFixed(0)}¢ /{" "}
                    {(book.yesBestAsk * 100).toFixed(0)}¢
                  </span>
                  <span>
                    {t("Spread")} {book.spreadPct.toFixed(1)}%
                  </span>
                </>
              )}
              {book?.url && (
                <a
                  href={book.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="nws-poly-ext"
                >
                  <ExternalLink size={11} aria-hidden="true" />
                </a>
              )}
            </div>
          </div>
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Close")}
            onClick={onClose}
          >
            <X size={14} aria-hidden="true" />
          </button>
        </div>

        {loading ? (
          <div className="nws-poly-loading">{t("Hydrating CLOB & rules…")}</div>
        ) : (
          <div className="nws-poly-body">
            {audit && (
              <div
                className={`nws-poly-audit ${audit.passed ? "is-pass" : "is-veto"}`}
              >
                <div className="nws-poly-audit-head">
                  <Shield size={13} aria-hidden="true" />
                  <span
                    className={`f-pill ${audit.passed ? "is-ok" : "is-danger"}`}
                  >
                    {audit.passed
                      ? t("Rule audit passed")
                      : t("Rule audit veto")}
                  </span>
                  {audit.code && (
                    <span className="f-pill f-mono">{audit.code}</span>
                  )}
                </div>
                <p className="nws-poly-audit-summary">{audit.summary}</p>
              </div>
            )}

            {book?.rulesPrimary && (
              <details className="nws-poly-rules">
                <summary>{t("Resolution rules")}</summary>
                <p>{book.rulesPrimary}</p>
                {book.resolutionSource && (
                  <span className="f-mono nws-poly-source">
                    {t("Source")}: {book.resolutionSource}
                  </span>
                )}
              </details>
            )}

            {(outcome === "YES"
              ? (book?.yesBids?.length ?? 0) + (book?.yesAsks?.length ?? 0)
              : (book?.noBids?.length ?? 0) + (book?.noAsks?.length ?? 0)) >
              0 && (
              <div
                className="nws-poly-depth"
                data-testid="polymarket-orderbook-depth"
              >
                <div className="nws-poly-depth-head">
                  <span>
                    {t("Orderbook Depth")} ({outcome})
                  </span>
                </div>
                <div className="nws-poly-depth-cols">
                  <div className="nws-poly-depth-col">
                    <span className="nws-poly-depth-lbl">{t("Bids")}</span>
                    {(outcome === "YES"
                      ? (book?.yesBids ?? [])
                      : (book?.noBids ?? [])
                    )
                      .slice(0, 5)
                      .map((lvl, idx) => (
                        <button
                          key={`b-${idx}-${lvl.price}`}
                          type="button"
                          className="nws-poly-depth-row is-bid f-mono"
                          onClick={() => setLimitPrice(lvl.price.toFixed(2))}
                        >
                          <span>{(lvl.price * 100).toFixed(1)}¢</span>
                          <span>{lvl.size.toFixed(0)}</span>
                        </button>
                      ))}
                  </div>
                  <div className="nws-poly-depth-col">
                    <span className="nws-poly-depth-lbl">{t("Asks")}</span>
                    {(outcome === "YES"
                      ? (book?.yesAsks ?? [])
                      : (book?.noAsks ?? [])
                    )
                      .slice(0, 5)
                      .map((lvl, idx) => (
                        <button
                          key={`a-${idx}-${lvl.price}`}
                          type="button"
                          className="nws-poly-depth-row is-ask f-mono"
                          onClick={() => setLimitPrice(lvl.price.toFixed(2))}
                        >
                          <span>{(lvl.price * 100).toFixed(1)}¢</span>
                          <span>{lvl.size.toFixed(0)}</span>
                        </button>
                      ))}
                  </div>
                </div>
              </div>
            )}

            <div className="nws-poly-controls">
              <div className="f-seg" role="group" aria-label={t("Execution")}>
                <button
                  type="button"
                  aria-pressed={execMode === "paper"}
                  onClick={() => setExecMode("paper")}
                >
                  {t("Paper")}
                </button>
                <button
                  type="button"
                  aria-pressed={execMode === "live"}
                  onClick={() => setExecMode("live")}
                >
                  {t("Live")}
                </button>
              </div>

              <div className="f-seg" role="group" aria-label={t("Outcome")}>
                <button
                  type="button"
                  aria-pressed={outcome === "YES"}
                  onClick={() => setOutcome("YES")}
                >
                  YES {((book?.yesBestAsk ?? market.yesProb) * 100).toFixed(0)}¢
                </button>
                <button
                  type="button"
                  aria-pressed={outcome === "NO"}
                  onClick={() => setOutcome("NO")}
                >
                  NO {((book?.noBestAsk ?? market.noProb) * 100).toFixed(0)}¢
                </button>
              </div>

              <div className="f-seg" role="group" aria-label={t("Side")}>
                <button
                  type="button"
                  aria-pressed={side === "buy"}
                  onClick={() => setSide("buy")}
                >
                  {t("Buy")}
                </button>
                <button
                  type="button"
                  aria-pressed={side === "sell"}
                  onClick={() => setSide("sell")}
                >
                  {t("Sell")}
                </button>
              </div>
            </div>

            <div className="nws-poly-fields">
              <label className="nws-poly-field">
                <span>{t("Notional USD")}</span>
                <input
                  type="number"
                  min="1"
                  step="5"
                  value={notionalUsd}
                  onChange={(e) => setNotionalUsd(e.target.value)}
                />
              </label>
              <label className="nws-poly-field">
                <span>{t("Limit Price")}</span>
                <input
                  type="number"
                  min="0.01"
                  max="0.99"
                  step="0.01"
                  placeholder={defaultPx.toFixed(2)}
                  value={limitPrice}
                  onChange={(e) => setLimitPrice(e.target.value)}
                />
              </label>
              {execMode === "live" && (
                <>
                  <label className="nws-poly-field nws-poly-field-wide">
                    <span>{t("EVM Signing Wallet")}</span>
                    <select
                      value={walletId}
                      onChange={(e) => setWalletId(e.target.value)}
                    >
                      {wallets.length === 0 ? (
                        <option value="">{t("No EVM trading wallet")}</option>
                      ) : (
                        wallets.map((w) => (
                          <option key={w.id} value={w.id} disabled={w.frozen}>
                            {w.name} ({w.address.slice(0, 6)}…
                            {w.address.slice(-4)})
                          </option>
                        ))
                      )}
                    </select>
                  </label>
                  {walletId && (
                    <>
                      <div className="nws-poly-l2-row nws-poly-field-wide">
                        <div className="nws-poly-bal-group f-mono">
                          <Wallet size={12} aria-hidden="true" />
                          {loadingReadiness && !readiness ? (
                            <span className="nws-poly-l2-hint">
                              {t("Checking Polygon…")}
                            </span>
                          ) : readiness ? (
                            <>
                              <span>
                                USDC.e ${readiness.usdceBalance.toFixed(2)}
                              </span>
                              <span>POL {readiness.polBalance.toFixed(3)}</span>
                              {!readiness.hasGas && (
                                <span className="f-pill is-warn">
                                  {t("Low POL gas")}
                                </span>
                              )}
                              {side === "buy" &&
                                Number(notionalUsd) > 0 &&
                                readiness.usdceBalance <
                                  Number(notionalUsd) && (
                                  <span className="f-pill is-warn">
                                    {t("Insufficient USDC.e")}
                                  </span>
                                )}
                              {readiness.usdceBalance < 1 &&
                                (readiness.nativeUsdcBalance ?? 0) >= 1 && (
                                  <span className="f-pill is-warn">
                                    {t("Swap USDC → USDC.e")} ($
                                    {(readiness.nativeUsdcBalance ?? 0).toFixed(
                                      2,
                                    )}
                                    )
                                  </span>
                                )}
                            </>
                          ) : (
                            <span className="nws-poly-l2-hint">Polygon</span>
                          )}
                        </div>
                        <div className="nws-poly-bal-actions">
                          <button
                            type="button"
                            className="wt-btn-soft nws-poly-sync-btn"
                            onClick={handleFundPolygon}
                          >
                            <span>{t("Fund Polygon")}</span>
                            <ArrowRight size={10} aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            className="f-icon-btn nws-poly-mini-refresh"
                            aria-label={t("Refresh balances")}
                            title={t("Refresh balances")}
                            disabled={loadingReadiness}
                            onClick={() => void handleRefreshReadiness()}
                          >
                            <RefreshCw size={11} aria-hidden="true" />
                          </button>
                        </div>
                      </div>

                      <div className="nws-poly-l2-row nws-poly-field-wide">
                        <span className="nws-poly-l2-hint">
                          {t("Account Mode")}
                        </span>
                        <div
                          className="f-seg"
                          role="group"
                          aria-label={t("Account Mode")}
                        >
                          {(
                            [
                              [0, "EOA"],
                              [1, t("Proxy")],
                              [2, t("Safe")],
                            ] as const
                          ).map(([code, lbl]) => (
                            <button
                              key={code}
                              type="button"
                              aria-pressed={sigType === code}
                              disabled={savingConfig}
                              onClick={() => {
                                setSigType(code);
                                if (code === 0) {
                                  void handleSaveWalletMode(0, "");
                                }
                              }}
                            >
                              {lbl}
                            </button>
                          ))}
                        </div>
                      </div>

                      {sigType > 0 && (
                        <div className="nws-poly-l2-row nws-poly-field-wide">
                          <input
                            type="text"
                            className="nws-poly-funder-input f-mono"
                            aria-label={t("Funder Address")}
                            placeholder={`${t("Funder Address")} (0x…)`}
                            value={funderAddress}
                            onChange={(e) => setFunderAddress(e.target.value)}
                          />
                          <button
                            type="button"
                            className="wt-btn-soft nws-poly-sync-btn"
                            disabled={savingConfig || !funderAddress.trim()}
                            onClick={() =>
                              void handleSaveWalletMode(sigType, funderAddress)
                            }
                          >
                            {t("Save")}
                          </button>
                        </div>
                      )}

                      <div className="nws-poly-l2-row nws-poly-field-wide">
                        {readiness?.usdcApproved && readiness?.ctfApproved ? (
                          <>
                            <span className="f-pill is-ok">
                              <Check size={11} aria-hidden="true" />
                              <span>{t("Approvals Ready")}</span>
                            </span>
                            <span className="f-mono nws-poly-l2-mask">
                              {readiness.negRiskReady ? "CTF + NegRisk" : "CTF"}
                            </span>
                          </>
                        ) : (
                          <>
                            <span className="nws-poly-l2-hint">
                              {t("Approvals needed")}
                              {readiness
                                ? ` (${readiness.missingApprovals})`
                                : ""}
                            </span>
                            <button
                              type="button"
                              className="wt-btn-soft"
                              disabled={
                                approving ||
                                submitting ||
                                (readiness != null && !readiness.hasGas)
                              }
                              onClick={() => void handleApproveContracts()}
                            >
                              <ShieldCheck size={12} aria-hidden="true" />
                              <span>
                                {approving
                                  ? t("Approving…")
                                  : t("Approve USDC.e & CTF")}
                              </span>
                            </button>
                          </>
                        )}
                      </div>

                      <div className="nws-poly-l2-row nws-poly-field-wide">
                        {l2Status?.derived ? (
                          <>
                            <span className="f-pill is-ok">
                              <Check size={11} aria-hidden="true" />
                              <span>{t("CLOB Key Ready")}</span>
                            </span>
                            {l2Status.apiKeyMasked && (
                              <span className="f-mono nws-poly-l2-mask">
                                {l2Status.apiKeyMasked}
                              </span>
                            )}
                          </>
                        ) : (
                          <>
                            <span className="nws-poly-l2-hint">
                              {t("CLOB L2 API key required")}
                            </span>
                            <button
                              type="button"
                              className="wt-btn-soft"
                              disabled={derivingL2 || submitting}
                              onClick={() => void handleDeriveL2()}
                            >
                              <KeyRound size={12} aria-hidden="true" />
                              <span>
                                {derivingL2
                                  ? t("Deriving…")
                                  : t("Derive CLOB Key")}
                              </span>
                            </button>
                          </>
                        )}
                      </div>
                    </>
                  )}
                </>
              )}
            </div>

            {error && <div className="nws-poly-error">{error}</div>}
            {notice && <div className="nws-poly-notice">{notice}</div>}

            <div className="nws-poly-actions">
              <button
                type="button"
                className="f-btn-primary"
                disabled={
                  submitting ||
                  derivingL2 ||
                  approving ||
                  (audit != null && !audit.passed) ||
                  (execMode === "live" &&
                    (!walletId ||
                      !l2Status?.derived ||
                      (readiness != null &&
                        (!readiness.usdcApproved || !readiness.ctfApproved))))
                }
                onClick={() => void handleSubmit()}
              >
                {submitting
                  ? t("Submitting…")
                  : `${side === "buy" ? t("Buy") : t("Sell")} ${outcome} (${execMode === "paper" ? t("Paper") : t("Live")})`}
              </button>
              {onAutomate && (
                <button
                  type="button"
                  className="wt-btn-soft"
                  onClick={() => {
                    onAutomate(market);
                    onClose();
                  }}
                >
                  <Zap size={12} aria-hidden="true" />
                  <span>{t("Automate")}</span>
                </button>
              )}
            </div>

            {orders.length > 0 && (
              <div className="nws-poly-orders">
                <div className="nws-poly-orders-head">
                  <span className="nws-poly-orders-title">
                    {t("Recent Orders")}
                  </span>
                  {execMode === "live" && walletId && l2Status?.derived && (
                    <button
                      type="button"
                      className="wt-btn-soft nws-poly-sync-btn"
                      title={t("Sync open orders")}
                      disabled={syncingOrders}
                      onClick={() => void handleSyncOrders()}
                    >
                      <RefreshCw size={11} aria-hidden="true" />
                      <span>{t("Sync")}</span>
                    </button>
                  )}
                </div>
                {orders.slice(0, 5).map((ord) => {
                  const cancellable =
                    ord.status !== "cancelled" &&
                    ord.status !== "closed_live" &&
                    ord.status !== "filled_live";
                  return (
                    <div key={ord.id} className="nws-poly-order-row f-mono">
                      <span
                        className={`f-pill ${ord.executionMode === "live" ? "is-warn" : "is-ok"}`}
                      >
                        {ord.executionMode}
                      </span>
                      <span>
                        {ord.side.toUpperCase()} {ord.outcome} $
                        {ord.notionalUsd.toFixed(2)} @{" "}
                        {ord.limitPrice.toFixed(2)}
                      </span>
                      <span>{ord.shares.toFixed(1)} sh</span>
                      {cancellable ? (
                        <button
                          type="button"
                          className="wt-btn-soft nws-poly-order-cancel"
                          disabled={cancellingId === ord.id}
                          onClick={() => void handleCancelOrder(ord)}
                        >
                          {t("Cancel")}
                        </button>
                      ) : (
                        <span className="f-pill nws-poly-order-status">
                          {ord.status}
                        </span>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </div>

      <StepUpModal
        mode={stepUp.stepUpMode}
        busy={submitting}
        passkeyEnabled={false}
        securityPosture={null}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        error={stepUp.stepUpError}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        onPasswordChange={stepUp.setStepUpPassword}
        onConfirmPasswordChange={stepUp.setStepUpPasswordConfirm}
        onSubmit={stepUp.handleSubmitStepUp}
        onSubmitPasskey={() => void stepUp.handleSubmitPasskeyStepUp()}
        onClose={stepUp.closeStepUpModal}
        t={t}
      />
    </div>
  );
}
