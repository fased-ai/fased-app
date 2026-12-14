import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Check, Copy, RefreshCw, Shield } from "../../icons";
import { Dialog } from "../shared";
import type { EVMWallet } from "../../evm-wallets";
import {
  fetchPrivateDepositStatus,
  quotePrivateDeposit,
  type CoreRequestOnly,
  type NearIntentsStatusResponse,
  type PrivateDepositChain,
  type PrivateDepositQuoteResponse,
  type SolanaWallet,
} from "../../wallets";
import { encodeQrMatrix } from "./wallet-helpers";

interface DepositSourcePreset {
  id: string;
  chain: PrivateDepositChain;
  asset: "ZEC" | "BTC" | "SOL" | "USDC" | "ETH";
  label: string;
  placeholderAmount: string;
  refundPlaceholder: string;
  isEvm?: boolean;
}

const DEPOSIT_SOURCES: DepositSourcePreset[] = [
  {
    id: "zcash:ZEC",
    chain: "zcash",
    asset: "ZEC",
    label: "Zcash (ZEC · Zodl / Zashi)",
    placeholderAmount: "0.05",
    refundPlaceholder: "t1... or u1...",
  },
  {
    id: "bitcoin:BTC",
    chain: "bitcoin",
    asset: "BTC",
    label: "Bitcoin (BTC)",
    placeholderAmount: "0.001",
    refundPlaceholder: "bc1...",
  },
  {
    id: "arbitrum:USDC",
    chain: "arbitrum",
    asset: "USDC",
    label: "Arbitrum (USDC)",
    placeholderAmount: "25",
    refundPlaceholder: "0x...",
    isEvm: true,
  },
  {
    id: "base:USDC",
    chain: "base",
    asset: "USDC",
    label: "Base (USDC)",
    placeholderAmount: "25",
    refundPlaceholder: "0x...",
    isEvm: true,
  },
  {
    id: "ethereum:USDC",
    chain: "ethereum",
    asset: "USDC",
    label: "Ethereum (USDC)",
    placeholderAmount: "25",
    refundPlaceholder: "0x...",
    isEvm: true,
  },
  {
    id: "optimism:USDC",
    chain: "optimism",
    asset: "USDC",
    label: "Optimism (USDC)",
    placeholderAmount: "25",
    refundPlaceholder: "0x...",
    isEvm: true,
  },
  {
    id: "polygon:USDC",
    chain: "polygon",
    asset: "USDC",
    label: "Polygon (USDC)",
    placeholderAmount: "25",
    refundPlaceholder: "0x...",
    isEvm: true,
  },
  {
    id: "solana:SOL",
    chain: "solana",
    asset: "SOL",
    label: "Solana (SOL · external)",
    placeholderAmount: "0.5",
    refundPlaceholder: "Solana refund address",
  },
  {
    id: "solana:USDC",
    chain: "solana",
    asset: "USDC",
    label: "Solana (USDC · external)",
    placeholderAmount: "25",
    refundPlaceholder: "Solana refund address",
  },
];

function statusLabel(
  raw: string | undefined,
  t: (key: string) => string,
): { text: string; toneClass: string } {
  switch ((raw || "PENDING_DEPOSIT").toUpperCase()) {
    case "SUCCESS":
      return { text: t("Settled"), toneClass: "is-ok" };
    case "PROCESSING":
      return { text: t("Settling"), toneClass: "is-warn" };
    case "KNOWN_DEPOSIT_TX":
      return { text: t("Deposit detected"), toneClass: "is-warn" };
    case "REFUNDED":
      return { text: t("Refunded"), toneClass: "is-danger" };
    case "FAILED":
      return { text: t("Failed"), toneClass: "is-danger" };
    default:
      return { text: t("Waiting for deposit"), toneClass: "" };
  }
}

function QrSvg({ text, label }: { text: string; label: string }) {
  const byteLen = useMemo(() => new TextEncoder().encode(text).length, [text]);
  const qr = useMemo(
    () => (byteLen > 0 && byteLen <= 78 ? encodeQrMatrix(text) : null),
    [text, byteLen],
  );
  if (!qr) return null;
  const quiet = 2;
  const viewSize = qr.size + quiet * 2;
  return (
    <div className="wt-wqr-box" aria-label={label}>
      <svg
        viewBox={`0 0 ${viewSize} ${viewSize}`}
        width={184}
        height={184}
        shapeRendering="crispEdges"
        role="img"
        aria-label={text}
      >
        <rect width={viewSize} height={viewSize} className="wt-wqr-bg" />
        {qr.modules.map((dark, idx) => {
          if (!dark) return null;
          const r = Math.floor(idx / qr.size);
          const c = idx % qr.size;
          return (
            <rect
              key={idx}
              x={c + quiet}
              y={r + quiet}
              width={1}
              height={1}
              className="wt-wqr-fg"
            />
          );
        })}
      </svg>
    </div>
  );
}

export function ReceiveModal({
  core,
  wallet,
  evmWallets = [],
  t,
  onClose,
}: {
  core?: CoreRequestOnly;
  wallet: SolanaWallet;
  evmWallets?: EVMWallet[];
  t: (key: string) => string;
  onClose: () => void;
}) {
  const [tab, setTab] = useState<"direct" | "private">("direct");
  const [copied, setCopied] = useState(false);

  // Private Deposit state
  const [targetAsset, setTargetAsset] = useState<"SOL" | "USDC">("SOL");
  const [sourceId, setSourceId] = useState<string>("zcash:ZEC");
  const [amount, setAmount] = useState("0.05");
  const [refundAddr, setRefundAddr] = useState("");
  const [busy, setBusy] = useState(false);
  const [errMsg, setErrMsg] = useState("");
  const [quote, setQuote] = useState<PrivateDepositQuoteResponse | null>(null);
  const [status, setStatus] = useState<NearIntentsStatusResponse | null>(null);
  const [copiedDeposit, setCopiedDeposit] = useState(false);

  const sourcePreset = useMemo(
    () => DEPOSIT_SOURCES.find((s) => s.id === sourceId) || DEPOSIT_SOURCES[0],
    [sourceId],
  );
  const needsRefund = sourcePreset.chain !== "solana";

  async function handleCopyDirect() {
    try {
      await navigator.clipboard.writeText(wallet.publicKey);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  }

  async function handleCopyDeposit() {
    if (!quote?.depositAddress) return;
    try {
      await navigator.clipboard.writeText(quote.depositAddress);
      setCopiedDeposit(true);
      window.setTimeout(() => setCopiedDeposit(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  }

  async function handleGenerateDeposit(e: FormEvent) {
    e.preventDefault();
    if (!core) return;
    setErrMsg("");
    const amtClean = amount.trim();
    if (!amtClean || Number(amtClean) <= 0) {
      setErrMsg(t("Enter an amount greater than 0"));
      return;
    }
    const refClean = refundAddr.trim();
    if (needsRefund && !refClean) {
      setErrMsg(t("Enter a refund address on the source chain"));
      return;
    }
    setBusy(true);
    try {
      const res = await quotePrivateDeposit(core, {
        targetChain: "solana",
        targetAsset,
        targetAddress: wallet.publicKey,
        sourceChain: sourcePreset.chain,
        sourceAsset: sourcePreset.asset,
        amountHuman: amtClean,
        refundAddress: refClean || undefined,
      });
      setQuote(res);
      setStatus({
        provider: res.provider,
        depositAddress: res.depositAddress,
        status: "PENDING_DEPOSIT",
      });
    } catch (err) {
      setErrMsg(
        err instanceof Error
          ? err.message
          : t("Could not generate deposit address"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function refreshStatus(depAddr: string) {
    if (!core || !depAddr) return;
    try {
      const st = await fetchPrivateDepositStatus(core, depAddr);
      setStatus(st);
    } catch {
      // ignore transient polling errors
    }
  }

  useEffect(() => {
    const depAddr = quote?.depositAddress;
    if (tab !== "private" || !core || !depAddr) return;
    const cur = (status?.status || "").toUpperCase();
    if (cur === "SUCCESS" || cur === "REFUNDED" || cur === "FAILED") return;
    const timer = window.setInterval(() => {
      void fetchPrivateDepositStatus(core, depAddr)
        .then((st) => setStatus(st))
        .catch(() => {});
    }, 5000);
    return () => window.clearInterval(timer);
  }, [tab, core, quote?.depositAddress, status?.status]);

  const statusInfo = statusLabel(status?.status, t);

  return (
    <Dialog title={`${t("Receive")} · ${wallet.name}`} onClose={onClose}>
      <div className="wt-form-stack">
        {core && (
          <div className="wt-tabs-underline" role="tablist">
            <button
              type="button"
              role="tab"
              aria-selected={tab === "direct"}
              className={tab === "direct" ? "is-selected" : undefined}
              onClick={() => setTab("direct")}
            >
              {t("Direct Address")}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === "private"}
              className={tab === "private" ? "is-selected" : undefined}
              onClick={() => setTab("private")}
            >
              <Shield size={13} aria-hidden="true" />
              <span>{t("Private Deposit")}</span>
            </button>
          </div>
        )}

        {tab === "direct" ? (
          <div className="wt-wreceive">
            <QrSvg text={wallet.publicKey} label={t("Wallet QR code")} />
            <code className="wt-wreceive-addr f-mono">{wallet.publicKey}</code>
            <button
              type="button"
              className="wt-btn-rose"
              onClick={() => void handleCopyDirect()}
            >
              {copied ? (
                <Check size={15} aria-hidden="true" />
              ) : (
                <Copy size={15} aria-hidden="true" />
              )}
              <span>{copied ? t("Copied") : t("Copy address")}</span>
            </button>
          </div>
        ) : (
          <div className="wt-form-stack">
            {errMsg && (
              <div className="wt-notice-err" role="alert">
                {errMsg}
              </div>
            )}

            {!quote ? (
              <form
                className="wt-form-stack"
                onSubmit={(e) => void handleGenerateDeposit(e)}
              >
                <span className="wt-wmeta-note">
                  {t(
                    "Fund this wallet from Zcash (Zodl/Zashi), Bitcoin, EVM, or external Solana via NEAR Intents. No API key required.",
                  )}
                </span>

                <div className="wt-wform-row2">
                  <label className="wt-field">
                    <span>{t("Receive Asset")}</span>
                    <div
                      className="f-seg"
                      role="group"
                      aria-label={t("Receive Asset")}
                    >
                      {(["SOL", "USDC"] as const).map((a) => (
                        <button
                          key={a}
                          type="button"
                          aria-pressed={targetAsset === a}
                          onClick={() => setTargetAsset(a)}
                        >
                          {a}
                        </button>
                      ))}
                    </div>
                  </label>

                  <label className="wt-field">
                    <span>{t("Fund From")}</span>
                    <select
                      value={sourceId}
                      onChange={(e) => {
                        const nextId = e.target.value;
                        const nextPreset =
                          DEPOSIT_SOURCES.find((s) => s.id === nextId) ||
                          DEPOSIT_SOURCES[0];
                        setSourceId(nextId);
                        setAmount(nextPreset.placeholderAmount);
                        setErrMsg("");
                        if (nextPreset.isEvm && evmWallets[0]?.address) {
                          setRefundAddr(evmWallets[0].address);
                        } else if (nextPreset.chain === "solana") {
                          setRefundAddr("");
                        } else if (refundAddr.trim().startsWith("0x")) {
                          setRefundAddr("");
                        }
                      }}
                    >
                      {DEPOSIT_SOURCES.map((s) => (
                        <option key={s.id} value={s.id}>
                          {s.label}
                        </option>
                      ))}
                    </select>
                  </label>
                </div>

                <label className="wt-field">
                  <span>{`${t("Amount")} (${sourcePreset.asset})`}</span>
                  <input
                    value={amount}
                    onChange={(e) => setAmount(e.target.value)}
                    placeholder={sourcePreset.placeholderAmount}
                    inputMode="decimal"
                    required
                  />
                </label>

                <label className="wt-field">
                  <span>{t("Refund Address")}</span>
                  <input
                    value={refundAddr}
                    onChange={(e) => setRefundAddr(e.target.value)}
                    placeholder={
                      needsRefund
                        ? sourcePreset.refundPlaceholder
                        : t("Optional (defaults to this wallet)")
                    }
                    spellCheck={false}
                    required={needsRefund}
                  />
                </label>

                <button type="submit" className="wt-btn-rose" disabled={busy}>
                  {t("Generate Deposit Address")}
                </button>
              </form>
            ) : (
              <div className="wt-wreceive">
                <QrSvg
                  text={quote.depositAddress}
                  label={t("One-Time Deposit Address")}
                />

                <code className="wt-wreceive-addr f-mono">
                  {quote.depositAddress}
                </code>

                {quote.depositMemo && (
                  <div className="wt-review-kv" style={{ width: "100%" }}>
                    <span>{t("Deposit Memo")}</span>
                    <code className="f-mono">{quote.depositMemo}</code>
                  </div>
                )}

                <div className="wt-review-box" style={{ width: "100%" }}>
                  <div className="wt-review-kv">
                    <span>{t("Send")}</span>
                    <strong className="f-mono">
                      {`${quote.amountInFormatted} ${quote.sourceAsset}`}
                    </strong>
                  </div>
                  <div className="wt-review-kv">
                    <span>{t("Receive")}</span>
                    <strong className="f-mono">
                      {`≈ ${quote.amountOutEstimate} ${quote.targetAsset}`}
                    </strong>
                  </div>
                  <div className="wt-review-kv">
                    <span>{t("Route")}</span>
                    <span className="f-mono">{quote.routeSummary}</span>
                  </div>
                  <div className="wt-review-kv">
                    <span>{t("Settlement Status")}</span>
                    <span className="wt-winline-badge">
                      <span className={`f-pill ${statusInfo.toneClass}`.trim()}>
                        {statusInfo.text}
                      </span>
                      <button
                        type="button"
                        className="wt-icon-btn"
                        aria-label={t("Refresh")}
                        onClick={() => void refreshStatus(quote.depositAddress)}
                      >
                        <RefreshCw size={12} aria-hidden="true" />
                      </button>
                    </span>
                  </div>
                  <span className="wt-wmeta-note">
                    {quote.privacyDisclosure}
                  </span>
                </div>

                <div className="wt-wform-row2" style={{ width: "100%" }}>
                  <button
                    type="button"
                    className="wt-btn-rose"
                    onClick={() => void handleCopyDeposit()}
                  >
                    {copiedDeposit ? (
                      <Check size={15} aria-hidden="true" />
                    ) : (
                      <Copy size={15} aria-hidden="true" />
                    )}
                    <span>
                      {copiedDeposit ? t("Copied") : t("Copy deposit address")}
                    </span>
                  </button>
                  <button
                    type="button"
                    className="wt-btn-soft"
                    onClick={() => {
                      setQuote(null);
                      setStatus(null);
                      setErrMsg("");
                    }}
                  >
                    {t("New Deposit Quote")}
                  </button>
                </div>
              </div>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
