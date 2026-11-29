import { useState, type FormEvent } from "react";
import { Dialog } from "../shared";
import {
  SOLANA_COMMON_TOKENS,
  type JupiterSwapQuoteResponse,
  type SolanaWallet,
  type WalletReview,
} from "../../wallets";
import {
  formatSolFromLamports,
  operationLabel,
  resolveRecipientLabel,
  shortAddress,
} from "./wallet-helpers";

export type SendSwapMode = "sol" | "spl" | "swap";

export function SendSwapModal({
  wallet,
  wallets,
  initialMode = "sol",
  initialMint = "",
  initialDecimals = "6",
  busy,
  t,
  onClose,
  onPrepareSend,
  onFetchSwapQuote,
  onPrepareSwap,
  onExecuteReview,
}: {
  wallet: SolanaWallet;
  wallets: SolanaWallet[];
  initialMode?: SendSwapMode;
  initialMint?: string;
  initialDecimals?: string;
  busy: boolean;
  t: (key: string) => string;
  onClose: () => void;
  onPrepareSend: (req: {
    operation: string;
    destination: string;
    amountHuman: string;
    mint?: string;
    decimals?: number;
    createDestAta?: boolean;
  }) => Promise<WalletReview | null>;
  onFetchSwapQuote: (req: {
    inputMint: string;
    outputMint: string;
    amountHuman: string;
    slippageBps: number;
  }) => Promise<JupiterSwapQuoteResponse | null>;
  onPrepareSwap: (req: {
    inputMint: string;
    outputMint: string;
    amountHuman: string;
    slippageBps: number;
  }) => Promise<JupiterSwapQuoteResponse | null>;
  onExecuteReview: (rev: WalletReview) => Promise<boolean>;
}) {
  const [mode, setMode] = useState<SendSwapMode>(initialMode);
  const [amount, setAmount] = useState("0.1");
  const [destination, setDestination] = useState("");
  const [tokenMint, setTokenMint] = useState(initialMint);
  const [tokenDecimals, setTokenDecimals] = useState(initialDecimals);
  const [createAta, setCreateAta] = useState(true);

  const [swapInMint, setSwapInMint] = useState(
    initialMode === "swap" && initialMint
      ? initialMint
      : SOLANA_COMMON_TOKENS[0].mint,
  );
  const [swapOutMint, setSwapOutMint] = useState(SOLANA_COMMON_TOKENS[1].mint);
  const [slippageBps, setSlippageBps] = useState("50");
  const [quote, setQuote] = useState<JupiterSwapQuoteResponse | null>(null);
  const [review, setReview] = useState<WalletReview | null>(null);

  const otherWallets = wallets.filter((w) => w.id !== wallet.id);

  async function handlePrepare(e: FormEvent) {
    e.preventDefault();
    if (mode === "swap") {
      const res = await onPrepareSwap({
        inputMint: swapInMint.trim(),
        outputMint: swapOutMint.trim(),
        amountHuman: amount.trim(),
        slippageBps: Number(slippageBps || "50"),
      });
      if (res) {
        setQuote(res);
        if (res.review) setReview(res.review);
      }
      return;
    }
    const rev = await onPrepareSend({
      operation:
        mode === "spl" ? "solana.splTransferChecked" : "solana.nativeTransfer",
      destination: destination.trim(),
      amountHuman: amount.trim(),
      ...(mode === "spl"
        ? {
            mint: tokenMint.trim(),
            decimals: Number(tokenDecimals || "6"),
            createDestAta: createAta,
          }
        : {}),
    });
    if (rev) setReview(rev);
  }

  return (
    <Dialog
      title={
        mode === "swap"
          ? `${t("Swap")} · ${wallet.name}`
          : `${t("Send")} · ${wallet.name}`
      }
      onClose={onClose}
    >
      <div className="wt-form-stack">
        <div className="wt-seg" role="tablist">
          {(
            [
              { id: "sol", label: "Send SOL" },
              { id: "spl", label: "Send Token" },
              { id: "swap", label: "Swap" },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={mode === item.id}
              aria-pressed={mode === item.id}
              onClick={() => {
                setMode(item.id);
                setQuote(null);
                setReview(null);
              }}
            >
              {t(item.label)}
            </button>
          ))}
        </div>

        <form className="wt-form-stack" onSubmit={(e) => void handlePrepare(e)}>
          {mode === "swap" ? (
            <>
              <label className="wt-field">
                <span>{t("From token")}</span>
                <input
                  value={swapInMint}
                  onChange={(e) => {
                    setSwapInMint(e.target.value);
                    setQuote(null);
                  }}
                  required
                />
              </label>
              <div className="wt-preset-chips">
                {SOLANA_COMMON_TOKENS.map((tok) => (
                  <button
                    key={`in-${tok.mint}`}
                    type="button"
                    aria-pressed={swapInMint === tok.mint}
                    onClick={() => {
                      setSwapInMint(tok.mint);
                      setQuote(null);
                    }}
                  >
                    {tok.symbol}
                  </button>
                ))}
                <button
                  type="button"
                  aria-label={t("Switch tokens")}
                  onClick={() => {
                    setSwapInMint(swapOutMint);
                    setSwapOutMint(swapInMint);
                    setQuote(null);
                  }}
                >
                  ⇅
                </button>
              </div>

              <label className="wt-field">
                <span>{t("To token")}</span>
                <input
                  value={swapOutMint}
                  onChange={(e) => {
                    setSwapOutMint(e.target.value);
                    setQuote(null);
                  }}
                  required
                />
              </label>
              <div className="wt-preset-chips">
                {SOLANA_COMMON_TOKENS.map((tok) => (
                  <button
                    key={`out-${tok.mint}`}
                    type="button"
                    aria-pressed={swapOutMint === tok.mint}
                    onClick={() => {
                      setSwapOutMint(tok.mint);
                      setQuote(null);
                    }}
                  >
                    {tok.symbol}
                  </button>
                ))}
              </div>

              <label className="wt-field">
                <span>{t("Amount")}</span>
                <div className="wt-amount-wrap">
                  <input
                    value={amount}
                    onChange={(e) => {
                      setAmount(e.target.value);
                      setQuote(null);
                    }}
                    required
                  />
                  <span className="wt-amount-suffix">
                    {SOLANA_COMMON_TOKENS.find((x) => x.mint === swapInMint)
                      ?.symbol ?? t("Token")}
                  </span>
                </div>
              </label>

              <div className="wt-field">
                <span>{t("Max slippage")}</span>
                <div className="wt-preset-chips">
                  {["10", "50", "100"].map((bps) => (
                    <button
                      key={bps}
                      type="button"
                      aria-pressed={slippageBps === bps}
                      onClick={() => {
                        setSlippageBps(bps);
                        setQuote(null);
                      }}
                    >
                      {`${Number(bps) / 100}%`}
                    </button>
                  ))}
                </div>
              </div>

              {quote && (
                <div className="wt-review-box">
                  <div className="wt-review-kv">
                    <span>{t("Receive")}</span>
                    <strong>{`${quote.outAmountHuman} ${quote.outputSymbol}`}</strong>
                  </div>
                  <div className="wt-review-kv">
                    <span>{t("Minimum")}</span>
                    <code className="f-mono">{`${quote.minOutAmountHuman} ${quote.outputSymbol}`}</code>
                  </div>
                  <div className="wt-review-kv">
                    <span>{t("Price impact")}</span>
                    <code className="f-mono">{`${quote.priceImpactPct}%`}</code>
                  </div>
                  {quote.routeHops.length > 0 && (
                    <div className="wt-review-kv">
                      <span>{t("Route")}</span>
                      <code className="f-mono">
                        {quote.routeHops.join(" → ")}
                      </code>
                    </div>
                  )}
                </div>
              )}

              <div className="wt-rail-btns">
                <button
                  type="button"
                  className="wt-btn-soft"
                  disabled={busy}
                  onClick={async () => {
                    const q = await onFetchSwapQuote({
                      inputMint: swapInMint.trim(),
                      outputMint: swapOutMint.trim(),
                      amountHuman: amount.trim(),
                      slippageBps: Number(slippageBps || "50"),
                    });
                    if (q) setQuote(q);
                  }}
                >
                  {t("Get quote")}
                </button>
                <button
                  type="submit"
                  className="wt-btn-rose-sm"
                  disabled={busy}
                >
                  {t("Review swap")}
                </button>
              </div>
            </>
          ) : (
            <>
              {mode === "spl" && (
                <>
                  <label className="wt-field">
                    <span>{t("Token address")}</span>
                    <input
                      value={tokenMint}
                      onChange={(e) => setTokenMint(e.target.value)}
                      placeholder="EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
                      required
                    />
                  </label>
                  <div className="wt-preset-chips">
                    {SOLANA_COMMON_TOKENS.filter((x) => x.symbol !== "SOL").map(
                      (tok) => (
                        <button
                          key={tok.mint}
                          type="button"
                          aria-pressed={tokenMint === tok.mint}
                          onClick={() => {
                            setTokenMint(tok.mint);
                            setTokenDecimals(String(tok.decimals));
                          }}
                        >
                          {tok.symbol}
                        </button>
                      ),
                    )}
                  </div>
                  <label className="wt-field">
                    <span>{t("Decimals")}</span>
                    <input
                      type="number"
                      min={0}
                      max={18}
                      value={tokenDecimals}
                      onChange={(e) => setTokenDecimals(e.target.value)}
                      required
                    />
                  </label>
                  <label className="wt-toggle-row">
                    <span>{t("Create recipient token account")}</span>
                    <input
                      type="checkbox"
                      checked={createAta}
                      onChange={(e) => setCreateAta(e.target.checked)}
                    />
                  </label>
                </>
              )}

              <label className="wt-field">
                <span>{t("Amount")}</span>
                <div className="wt-amount-wrap">
                  <input
                    value={amount}
                    onChange={(e) => setAmount(e.target.value)}
                    required
                  />
                  <span className="wt-amount-suffix">
                    {mode === "spl"
                      ? (SOLANA_COMMON_TOKENS.find((x) => x.mint === tokenMint)
                          ?.symbol ?? t("Token"))
                      : "SOL"}
                  </span>
                </div>
              </label>

              <label className="wt-field">
                <span>{t("Recipient")}</span>
                <input
                  value={destination}
                  onChange={(e) => setDestination(e.target.value)}
                  placeholder={t("Paste Solana address or pick a wallet")}
                  spellCheck={false}
                  required
                />
              </label>

              {otherWallets.length > 0 && (
                <div className="wt-preset-chips">
                  {otherWallets.map((w) => (
                    <button
                      key={w.id}
                      type="button"
                      aria-pressed={destination === w.handle}
                      onClick={() => setDestination(w.handle)}
                    >
                      {w.name}
                    </button>
                  ))}
                </div>
              )}

              <button type="submit" className="wt-btn-rose" disabled={busy}>
                <span>{t("Review transfer")}</span>
              </button>
            </>
          )}
        </form>

        {review && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Action")}</span>
              <strong>{operationLabel(review.operation)}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Recipient")}</span>
              <strong>
                {resolveRecipientLabel(review.destination, wallets)}
              </strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Amount")}</span>
              <strong>{`${review.amountHuman} ${review.symbol || "SOL"}`}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Network fee")}</span>
              <code className="f-mono">{`~${formatSolFromLamports(review.estimatedFeeLamports)} SOL`}</code>
            </div>
            <div className="wt-review-kv">
              <span>{t("Simulation")}</span>
              <strong>
                {review.simulationOk
                  ? t("Passed")
                  : review.simulationError || t("Failed")}
              </strong>
            </div>

            <details className="wt-wadv">
              <summary>{t("Technical details")}</summary>
              <div className="wt-form-stack wt-wadv-body">
                <div className="wt-review-kv">
                  <span>{t("Destination")}</span>
                  <code className="f-mono">
                    {shortAddress(review.destination, 8, 8)}
                  </code>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Expires")}</span>
                  <code className="f-mono">
                    {new Date(review.expiresAt * 1000).toLocaleTimeString()}
                  </code>
                </div>
                <div className="wt-review-kv">
                  <span>{t("Digest")}</span>
                  <code className="f-mono">
                    {shortAddress(review.txDigest, 8, 8)}
                  </code>
                </div>
              </div>
            </details>

            <button
              type="button"
              className="wt-btn-rose"
              disabled={busy || !review.simulationOk}
              onClick={async () => {
                const ok = await onExecuteReview(review);
                if (ok) onClose();
              }}
            >
              <span>
                {t(
                  review.custody === "hardware_standard"
                    ? "Sign on Hardware"
                    : "Approve & Send",
                )}
              </span>
            </button>
          </div>
        )}
      </div>
    </Dialog>
  );
}
