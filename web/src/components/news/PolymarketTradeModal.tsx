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
  polymarketQuote,
  maxPolymarketOrderUSD,
  cancelPolymarketOrder,
  submitPaperOrder,
  canCancelPolymarketOrder,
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
  const [loading, setLoading] = useState(true);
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
    setData(null);
    setOrders([]);
    setWalletId("");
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

  const isNegRisk = Boolean(data?.book?.negRisk && data.book.version !== "v2");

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

  const price = limitPrice.trim() ? Number(limitPrice) : defaultPx;
  const asset = outcome === "YES" ? book?.yesTokenId : book?.noTokenId;
  const quote = polymarketQuote(book, notionalUsd, price);
  const position = book?.version === "v2";
  const allowance =
    readiness &&
    (position
      ? readiness.positionAllowance
      : isNegRisk
        ? Math.min(readiness.allowanceNegRisk, readiness.allowanceAdapter)
        : readiness.allowanceCtf);
  const operator =
    readiness &&
    (position
      ? readiness.positionApproved
      : isNegRisk
        ? readiness.negRiskExchangeApproved && readiness.negRiskAdapterApproved
        : readiness.ctfExchangeApproved);
  const approvalAmount = quote ? String(quote.totalAtoms / 1e6) : "";
  const liveOrdersSupported = !!(
    asset &&
    quote &&
    book?.acceptingOrders &&
    !book.closed &&
    audit?.passed &&
    !data?.builder.enabled &&
    !loadingReadiness &&
    readiness?.walletId === walletId &&
    readiness.chainId === 137 &&
    l2Status?.derived &&
    l2Status.walletId === walletId &&
    l2Status.chainId === 137 &&
    (side === "sell"
      ? operator
      : allowance != null &&
        Math.round(Math.min(allowance, readiness.collateralBalance) * 1e6) >=
          quote.totalAtoms)
  );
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
      if (!quote || side !== "buy")
        throw new Error(t("Enter a positive USD amount."));
      const req = {
        walletId,
        network: "polygon" as const,
        includeNegRisk: isNegRisk,
        version: book?.version,
        maxApprovalUsd: Number(approvalAmount),
      };
      const { approval } = await approvePolymarketContracts(core, {
        ...req,
        dryRun: true,
      });
      const pending = approval.results.filter(
        (row) => row.state === "simulated",
      );
      if (!pending.length) {
        setNotice(t("Approved"));
        return;
      }
      const rows = approval.results.map((row) => ({
        label: row.label,
        value: approvalAmount + " pUSD",
      }));
      await stepUp.runWithStepUp(
        "polymarket-approve",
        walletId,
        async (token) => {
          const result = await approvePolymarketContracts(
            core,
            { ...req, dryRun: false },
            token,
          );
          setReadiness(
            result.readiness?.walletId === walletId ? result.readiness : null,
          );
          setNotice(
            result.approval.results
              .map((r) => r.label + " · " + r.state)
              .join(" • "),
          );
        },
        undefined,
        undefined,
        [
          { label: t("Wallet"), value: approval.address },
          ...rows,
          { label: t("Network"), value: "Polygon · POL gas" },
        ],
        approval.results.map((row) => ({
          label: row.label,
          value: row.spender,
          mono: true,
        })),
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
    if (execMode !== "live" || !canCancelPolymarketOrder(ord, walletId)) return;
    setCancellingId(ord.id);
    setError("");
    setNotice("");
    try {
      await stepUp.runWithStepUp(
        "polymarket-order",
        walletId,
        async (token) => {
          const { order } = await cancelPolymarketOrder(core, ord.id, token);
          setOrders((prev) =>
            prev.map((item) => (item.id === order.id ? order : item)),
          );
          setNotice(
            order.status === "cancel_pending"
              ? t("Pending")
              : t("Order cancelled"),
          );
        },
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setCancellingId("");
    }
  }

  async function handleSubmit() {
    if (!market || !quote || !audit?.passed) return;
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
        notionalUsd: Number(notionalUsd),
        limitPrice: price,
        ...(execMode === "live"
          ? {
              expectedSpend: String(quote.totalAtoms),
              expectedAsset: asset,
              expectedVersion: book?.version,
            }
          : {}),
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
        if (!liveOrdersSupported) throw new Error(t("Live orders unavailable"));
        if (!walletId) {
          setError(t("Select an EVM trading wallet for live execution."));
          return;
        }
        await stepUp.runWithStepUp(
          "evm-sign",
          walletId,
          async (token) => {
            const res = await submitPolymarketOrder(core, payload, token);
            setNotice(
              `${res.order.side.toUpperCase()} ${res.order.outcome} $${res.order.notionalUsd.toFixed(2)} @ ${res.order.fillPrice ?? res.order.limitPrice} (${res.order.status})`,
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
          },
          undefined,
          undefined,
          [
            {
              label: market.question,
              value:
                side.toUpperCase() +
                " " +
                outcome +
                " · " +
                quote.shares +
                " @ " +
                price,
            },
            { label: t("Fee"), value: quote.fee + " pUSD" },
            { label: t("Wallet"), value: readiness?.address ?? walletId },
          ],
        );
      } else {
        const res = await submitPaperOrder(core, payload);
        setNotice(
          `${res.order.side.toUpperCase()} ${res.order.outcome} $${res.order.notionalUsd.toFixed(2)} @ ${res.order.fillPrice ?? res.order.limitPrice} (${res.order.status})`,
        );
        setOrders((previous) =>
          [
            res.order,
            ...previous.filter((order) => order.id !== res.order.id),
          ].slice(0, 10),
        );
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
                          onClick={() => setLimitPrice(String(lvl.price))}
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
                          onClick={() => setLimitPrice(String(lvl.price))}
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
                  min="0.000001"
                  max={maxPolymarketOrderUSD}
                  step="0.000001"
                  value={notionalUsd}
                  onChange={(e) => setNotionalUsd(e.target.value)}
                />
              </label>
              <label className="nws-poly-field">
                <span>{t("Limit Price")}</span>
                <input
                  type="number"
                  min={book?.tickSize || 0.01}
                  max={1 - (book?.tickSize || 0.01)}
                  step={book?.tickSize || 0.01}
                  placeholder={String(defaultPx)}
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
                                pUSD ${readiness.collateralBalance.toFixed(2)}
                              </span>
                              <span>POL {readiness.polBalance.toFixed(3)}</span>
                              {!readiness.hasGas && (
                                <span className="f-pill is-warn">
                                  {t("Low POL gas")}
                                </span>
                              )}
                              {side === "buy" &&
                                Number(notionalUsd) > 0 &&
                                readiness.collateralBalance <
                                  Number(notionalUsd) && (
                                  <span className="f-pill is-warn">
                                    {t("Insufficient pUSD")}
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
                        <span className="nws-poly-l2-hint">
                          {position
                            ? "Exchange V3"
                            : isNegRisk
                              ? t("3 spenders · per spender")
                              : t("CTF Exchange V2")}
                        </span>
                        <button
                          type="button"
                          className="wt-btn-soft"
                          disabled={
                            approving ||
                            submitting ||
                            !book ||
                            loadingReadiness ||
                            !readiness ||
                            readiness.walletId !== walletId ||
                            !quote ||
                            side !== "buy" ||
                            !walletId ||
                            sigType !== 0
                          }
                          onClick={() => void handleApproveContracts()}
                        >
                          <ShieldCheck size={12} aria-hidden="true" />
                          <span>
                            {t("Approve")} · {approvalAmount || "—"} pUSD
                          </span>
                        </button>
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

            {quote && (
              <span className="nws-poly-field-wide">
                {quote.shares} × {price} · {t("Fee")} ≈ {quote.fee} pUSD
              </span>
            )}
            {!quote && !error && (
              <span role="status" className="nws-poly-field-wide">
                {book?.fees
                  ? t("Check amount and price")
                  : t("Quote unavailable")}
              </span>
            )}
            {execMode === "live" && quote && !liveOrdersSupported && (
              <span className="f-pill is-warn">
                {t("Live orders unavailable")}
              </span>
            )}
            <div className="nws-poly-actions">
              <button
                type="button"
                className="f-btn-primary"
                disabled={
                  submitting ||
                  derivingL2 ||
                  approving ||
                  !quote ||
                  !audit?.passed ||
                  (execMode === "live" && !liveOrdersSupported)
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

            {(orders.length > 0 ||
              (execMode === "live" && walletId && l2Status?.derived)) && (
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
                    execMode === "live" &&
                    canCancelPolymarketOrder(ord, walletId);
                  const status =
                    {
                      filled_live: t("Filled"),
                      filled_paper: t("Filled"),
                      submitted_live: t("Submitted"),
                      cancel_pending: t("Pending"),
                      cancelled: t("Cancelled"),
                      partially_filled_cancelled: t("Cancelled"),
                      rejected: t("Rejected"),
                    }[ord.status] ?? ord.status;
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
                        {ord.fillPrice || ord.limitPrice}
                      </span>
                      <span>
                        {ord.matchedShares &&
                        ord.matchedShares !== "0" &&
                        ord.status !== "filled_live"
                          ? `${t("Filled")} ${ord.matchedShares}/`
                          : ""}
                        {ord.shares} sh
                      </span>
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
                          {status}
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
