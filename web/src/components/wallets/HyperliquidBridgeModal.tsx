import { useState, type FormEvent } from "react";
import { ArrowLeftRight } from "../../icons";
import { Dialog } from "../shared";
import {
  prepareHyperliquidBridgeDeposit,
  quoteHyperliquidBridge,
  type CoreRequestOnly,
  type HyperliquidBridgeQuoteResponse,
  type SolanaWallet,
  type VenueAccountPublic,
  type WalletReview,
} from "../../wallets";
import { SimulationDiffCard } from "./SimulationDiffCard";
import { shortAddress } from "./wallet-helpers";

export function HyperliquidBridgeModal({
  core,
  wallets,
  defaultAccount,
  t,
  onExecuteReview,
  onClose,
}: {
  core: CoreRequestOnly;
  wallets: SolanaWallet[];
  defaultAccount?: VenueAccountPublic | null;
  t: (key: string) => string;
  onExecuteReview?: (rev: WalletReview) => Promise<boolean>;
  onClose: () => void;
}) {
  const [sourceWalletId, setSourceWalletId] = useState(
    wallets.find((w) => w.custody === "native_signer")?.id ?? "",
  );
  const [sourceAsset, setSourceAsset] = useState<"USDC" | "SOL">("USDC");
  const [amountHuman, setAmountHuman] = useState("100");
  const [destination, setDestination] = useState<"hypercore" | "hyperevm">(
    "hypercore",
  );
  const [destinationAddress, setDestinationAddress] = useState(
    defaultAccount?.mainAddress || defaultAccount?.agentAddress || "",
  );
  const [provider, setProvider] = useState<"relay" | "lifi">("relay");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [quote, setQuote] = useState<HyperliquidBridgeQuoteResponse | null>(
    null,
  );
  const [review, setReview] = useState<WalletReview | null>(null);

  async function handleQuote(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setQuote(null);
    setReview(null);
    try {
      const res = await quoteHyperliquidBridge(core, {
        sourceWalletId: sourceWalletId || undefined,
        sourceAsset,
        amountHuman: amountHuman.trim(),
        destination,
        destinationAddress: destinationAddress.trim(),
        provider,
      });
      setQuote(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not quote bridge route",
      );
    } finally {
      setBusy(false);
    }
  }

  async function handlePrepareDeposit() {
    if (!quote?.depositAddress || !sourceWalletId) return;
    setBusy(true);
    setError("");
    try {
      const res = await prepareHyperliquidBridgeDeposit(core, {
        sourceWalletId,
        sourceAsset,
        amountHuman: quote.amountHuman,
        destination,
        destinationAddress: quote.destinationAddress,
        depositAddress: quote.depositAddress,
        provider,
      });
      setReview(res.review);
    } catch (err) {
      setError(
        err instanceof Error
          ? err.message
          : "Could not prepare bridge deposit transaction",
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={t("Bridge & Fund Hyperliquid")} onClose={onClose}>
      <div className="wt-wmodal-stack">
        {error && <div className="wt-notice-err">{error}</div>}
        <form className="wt-wform" onSubmit={(e) => void handleQuote(e)}>
          {wallets.length > 0 && (
            <label className="wt-field">
              <span>{t("Source Solana wallet")}</span>
              <select
                value={sourceWalletId}
                onChange={(e) => setSourceWalletId(e.target.value)}
              >
                {wallets.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name}
                  </option>
                ))}
              </select>
            </label>
          )}
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Asset")}</span>
              <select
                value={sourceAsset}
                onChange={(e) =>
                  setSourceAsset(e.target.value as "USDC" | "SOL")
                }
              >
                <option value="USDC">USDC (Solana)</option>
                <option value="SOL">SOL (Solana)</option>
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Amount")}</span>
              <input
                value={amountHuman}
                onChange={(e) => setAmountHuman(e.target.value)}
                inputMode="decimal"
                placeholder="100"
                required
              />
            </label>
          </div>
          <div className="wt-wform-row2">
            <label className="wt-field">
              <span>{t("Destination")}</span>
              <select
                value={destination}
                onChange={(e) =>
                  setDestination(e.target.value as "hypercore" | "hyperevm")
                }
              >
                <option value="hypercore">HyperCore (Perps USDC)</option>
                <option value="hyperevm">HyperEVM</option>
              </select>
            </label>
            <label className="wt-field">
              <span>{t("Bridge route")}</span>
              <select
                value={provider}
                onChange={(e) =>
                  setProvider(e.target.value as "relay" | "lifi")
                }
              >
                <option value="relay">Relay Intent (~18s)</option>
                <option value="lifi">LI.FI / CCTP</option>
              </select>
            </label>
          </div>
          <label className="wt-field">
            <span>{t("Hyperliquid 0x address")}</span>
            <input
              value={destinationAddress}
              onChange={(e) => setDestinationAddress(e.target.value)}
              placeholder="0x..."
              required
            />
          </label>
          <button type="submit" className="wt-btn-rose" disabled={busy}>
            <ArrowLeftRight size={14} aria-hidden="true" />
            <span>{t("Get bridge quote")}</span>
          </button>
        </form>

        {quote && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Route")}</span>
              <strong>{quote.routeSummary}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Estimated receive")}</span>
              <strong className="f-mono">{`${quote.receiveUsdc} USDC`}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Bridge + gas fee")}</span>
              <span className="f-mono">
                {`$${(quote.bridgeFeeUsd + quote.gasFeeUsd).toFixed(2)} · ~${quote.etaSeconds}s`}
              </span>
            </div>
            {quote.builderFeeRatePct && (
              <div className="wt-review-kv">
                <span>{t("Perps builder fee")}</span>
                <span className="f-mono">{quote.builderFeeRatePct}</span>
              </div>
            )}
            {quote.depositAddress && (
              <div className="wt-review-kv">
                <span>{t("Solver deposit")}</span>
                <span className="f-mono" data-tooltip={quote.depositAddress}>
                  {shortAddress(quote.depositAddress, 6, 6)}
                </span>
              </div>
            )}
            {quote.depositReady && sourceWalletId && !review && (
              <button
                type="button"
                className="wt-btn-rose-sm"
                disabled={busy}
                onClick={() => void handlePrepareDeposit()}
              >
                {t("Review & sign Solana deposit")}
              </button>
            )}
          </div>
        )}

        {review && (
          <div className="wt-review-box">
            {review.simPreview && <SimulationDiffCard review={review} t={t} />}
            {onExecuteReview && (
              <button
                type="button"
                className="wt-btn-rose"
                disabled={busy || !review.simulationOk}
                onClick={async () => {
                  const ok = await onExecuteReview(review);
                  if (ok) onClose();
                }}
              >
                {t("Approve & fund Hyperliquid")}
              </button>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
