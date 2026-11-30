import { useMemo, useState, type FormEvent } from "react";
import { ChevronDown, Search } from "../../icons";
import { Dialog } from "../shared";
import {
  SOLANA_COMMON_TOKENS,
  type JupiterSwapQuoteResponse,
  type SolanaWallet,
  type WalletBalanceResult,
  type WalletReview,
} from "../../wallets";
import { TokenAvatar } from "./TokenAvatar";
import {
  formatSolFromLamports,
  formatUsdValue,
  operationLabel,
  resolveRecipientLabel,
  shortAddress,
} from "./wallet-helpers";

export type SendSwapMode = "send" | "swap";

const NATIVE_SOL_MINT = "So11111111111111111111111111111111111111112";
const SOL_FEE_RESERVE_SOL = 0.002;

interface HeldAssetOption {
  kind: "sol" | "spl";
  mint: string;
  symbol: string;
  name: string;
  decimals: number;
  logoUri: string;
  balanceHuman: string;
  balanceNum: number;
  priceUsd: number;
  valueUsd: number;
  tokenProgram?: string;
}

export function SendSwapModal({
  wallet,
  wallets,
  balance,
  initialMode = "send",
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
  balance?: WalletBalanceResult;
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
  const mode: SendSwapMode = initialMode;

  const heldAssets = useMemo<HeldAssetOption[]>(() => {
    const solNum = Number(balance?.sol || "0");
    const list: HeldAssetOption[] = [
      {
        kind: "sol",
        mint: NATIVE_SOL_MINT,
        symbol: "SOL",
        name: "Solana",
        decimals: 9,
        logoUri: "/wen/sol-icon.svg",
        balanceHuman: balance?.sol || "0",
        balanceNum: Number.isFinite(solNum) ? solNum : 0,
        priceUsd: balance?.solPriceUsd || 0,
        valueUsd: balance?.solValueUsd || 0,
      },
    ];
    for (const tok of balance?.tokens ?? []) {
      const num = Number(tok.amountHuman || "0");
      list.push({
        kind: "spl",
        mint: tok.mint,
        symbol: tok.symbol || shortAddress(tok.mint, 4, 4),
        name: tok.name || shortAddress(tok.mint, 4, 4),
        decimals: tok.decimals,
        logoUri: tok.logoUri || "",
        balanceHuman: tok.amountHuman,
        balanceNum: Number.isFinite(num) ? num : 0,
        priceUsd: tok.priceUsd || 0,
        valueUsd: tok.valueUsd || 0,
        tokenProgram: tok.tokenProgram,
      });
    }
    return list;
  }, [balance]);

  const [selectedMint, setSelectedMint] = useState<string>(() => {
    if (initialMint && initialMint !== NATIVE_SOL_MINT) return initialMint;
    return NATIVE_SOL_MINT;
  });
  const [assetMenuOpen, setAssetMenuOpen] = useState(false);
  const [assetQuery, setAssetQuery] = useState("");
  const [amount, setAmount] = useState("");
  const [destination, setDestination] = useState("");
  const [createAta, setCreateAta] = useState(true);
  const [localError, setLocalError] = useState("");

  // Swap state (upgraded further in Phase 4 to full Jupiter Swap API v2)
  const [swapInMint, setSwapInMint] = useState(
    initialMode === "swap" && initialMint ? initialMint : NATIVE_SOL_MINT,
  );
  const [swapOutMint, setSwapOutMint] = useState(SOLANA_COMMON_TOKENS[1].mint);
  const [slippageBps, setSlippageBps] = useState("50");
  const [quote, setQuote] = useState<JupiterSwapQuoteResponse | null>(null);
  const [review, setReview] = useState<WalletReview | null>(null);

  const selectedAsset = useMemo<HeldAssetOption>(() => {
    const match = heldAssets.find((a) => a.mint === selectedMint);
    if (match) return match;
    if (selectedMint && selectedMint !== NATIVE_SOL_MINT) {
      return {
        kind: "spl",
        mint: selectedMint,
        symbol: shortAddress(selectedMint, 4, 4),
        name: shortAddress(selectedMint, 4, 4),
        decimals: Number(initialDecimals || "6"),
        logoUri: "",
        balanceHuman: "0",
        balanceNum: 0,
        priceUsd: 0,
        valueUsd: 0,
      };
    }
    return heldAssets[0];
  }, [heldAssets, selectedMint, initialDecimals]);

  const filteredAssets = useMemo(() => {
    const q = assetQuery.trim().toLowerCase();
    if (!q) return heldAssets;
    return heldAssets.filter(
      (a) =>
        a.symbol.toLowerCase().includes(q) ||
        a.name.toLowerCase().includes(q) ||
        a.mint.toLowerCase().includes(q),
    );
  }, [heldAssets, assetQuery]);

  const otherWallets = wallets.filter((w) => w.id !== wallet.id);

  function applyPercent(pct: number) {
    setLocalError("");
    setReview(null);
    if (selectedAsset.balanceNum <= 0) {
      setAmount("0");
      return;
    }
    let avail = selectedAsset.balanceNum;
    if (selectedAsset.kind === "sol") {
      const policyReserve =
        Number(wallet.policy.minReserveLamports || "0") / 1e9;
      const reserve = Math.max(SOL_FEE_RESERVE_SOL, policyReserve);
      avail = Math.max(0, avail - reserve);
    }
    const val = pct === 100 ? avail : (avail * pct) / 100;
    const dec = Math.min(6, selectedAsset.decimals);
    setAmount(val > 0 ? val.toFixed(dec).replace(/\.?0+$/, "") : "0");
  }

  const estSendUsd = useMemo(() => {
    const n = Number(amount || "0");
    if (!Number.isFinite(n) || n <= 0 || selectedAsset.priceUsd <= 0) return "";
    return formatUsdValue(n * selectedAsset.priceUsd);
  }, [amount, selectedAsset.priceUsd]);

  async function handlePrepare(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    if (mode === "swap") {
      try {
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
      } catch (err) {
        setLocalError(
          err instanceof Error ? err.message : t("Could not prepare swap"),
        );
      }
      return;
    }
    const amtClean = amount.trim();
    const destClean = destination.trim();
    if (!amtClean || Number(amtClean) <= 0) {
      setLocalError(t("Enter an amount greater than 0"));
      return;
    }
    if (!destClean) {
      setLocalError(t("Enter a recipient address or choose a wallet"));
      return;
    }
    try {
      const rev = await onPrepareSend({
        operation:
          selectedAsset.kind === "spl"
            ? "solana.splTransferChecked"
            : "solana.nativeTransfer",
        destination: destClean,
        amountHuman: amtClean,
        ...(selectedAsset.kind === "spl"
          ? {
              mint: selectedAsset.mint,
              decimals: selectedAsset.decimals,
              createDestAta: createAta,
            }
          : {}),
      });
      if (rev) setReview(rev);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not prepare transfer"),
      );
    }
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
        {localError && (
          <div className="wt-notice-err" role="alert">
            {localError}
          </div>
        )}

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
                    placeholder="0.1"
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
            </>
          ) : (
            <>
              {/* Unified Asset Dropdown */}
              <div className="wt-field">
                <span>{t("Asset")}</span>
                <div className="wt-asset-select-wrap">
                  <button
                    type="button"
                    className="wt-asset-select-btn"
                    aria-expanded={assetMenuOpen}
                    aria-label={t("Select asset")}
                    onClick={() => setAssetMenuOpen((v) => !v)}
                  >
                    <div className="wt-tok-left">
                      <TokenAvatar
                        mint={selectedAsset.mint}
                        symbol={selectedAsset.symbol}
                        logoUri={selectedAsset.logoUri}
                        size={24}
                      />
                      <div className="wt-tok-meta">
                        <strong>{selectedAsset.symbol}</strong>
                        <span className="wt-wmeta-note">
                          {selectedAsset.name}
                        </span>
                      </div>
                    </div>
                    <div className="wt-asset-select-right">
                      <div className="wt-tok-val f-mono">
                        <strong>{`${selectedAsset.balanceHuman} ${selectedAsset.symbol}`}</strong>
                        {selectedAsset.valueUsd > 0 && (
                          <span className="wt-wmeta-note">
                            {formatUsdValue(selectedAsset.valueUsd)}
                          </span>
                        )}
                      </div>
                      <ChevronDown size={14} aria-hidden="true" />
                    </div>
                  </button>

                  {assetMenuOpen && (
                    <div className="wt-asset-dropdown">
                      <div className="wt-asset-search">
                        <Search size={13} aria-hidden="true" />
                        <input
                          type="text"
                          value={assetQuery}
                          onChange={(e) => setAssetQuery(e.target.value)}
                          placeholder={t("Search wallet tokens")}
                          autoFocus
                        />
                      </div>
                      <div className="wt-asset-list">
                        {filteredAssets.map((asset) => (
                          <button
                            key={asset.mint}
                            type="button"
                            className={`wt-asset-option${asset.mint === selectedAsset.mint ? " is-selected" : ""}`}
                            onClick={() => {
                              setSelectedMint(asset.mint);
                              setAssetMenuOpen(false);
                              setAssetQuery("");
                              setReview(null);
                              setAmount("");
                            }}
                          >
                            <div className="wt-tok-left">
                              <TokenAvatar
                                mint={asset.mint}
                                symbol={asset.symbol}
                                logoUri={asset.logoUri}
                                size={24}
                              />
                              <div className="wt-tok-meta">
                                <div className="wt-tok-title">
                                  <strong>{asset.symbol}</strong>
                                  {asset.tokenProgram === "token-2022" && (
                                    <span className="wt-tok-tag">T22</span>
                                  )}
                                </div>
                                <span className="wt-wmeta-note">
                                  {asset.name}
                                </span>
                              </div>
                            </div>
                            <div className="wt-tok-val f-mono">
                              <strong>{asset.balanceHuman}</strong>
                              {asset.valueUsd > 0 && (
                                <span className="wt-wmeta-note">
                                  {formatUsdValue(asset.valueUsd)}
                                </span>
                              )}
                            </div>
                          </button>
                        ))}
                        {filteredAssets.length === 0 && (
                          <div className="wt-wempty-inline">
                            {t("No matching tokens in wallet")}
                          </div>
                        )}
                      </div>
                    </div>
                  )}
                </div>
              </div>

              {/* Amount + 25/50/75/Max chips */}
              <div className="wt-field">
                <div className="wt-field-head">
                  <span>{t("Amount")}</span>
                  <span className="wt-wmeta-note f-mono">
                    {`${t("Available")}: ${selectedAsset.balanceHuman} ${selectedAsset.symbol}`}
                  </span>
                </div>
                <div className="wt-amount-wrap">
                  <input
                    value={amount}
                    onChange={(e) => {
                      setAmount(e.target.value);
                      setReview(null);
                    }}
                    placeholder="0.00"
                    inputMode="decimal"
                    required
                  />
                  <span className="wt-amount-suffix">
                    {selectedAsset.symbol}
                  </span>
                </div>
                <div className="wt-amount-bar">
                  <div className="wt-preset-chips">
                    {[25, 50, 75, 100].map((pct) => (
                      <button
                        key={pct}
                        type="button"
                        onClick={() => applyPercent(pct)}
                      >
                        {pct === 100 ? t("Max") : `${pct}%`}
                      </button>
                    ))}
                  </div>
                  {estSendUsd && (
                    <span className="wt-wmeta-note f-mono">
                      {`≈ ${estSendUsd}`}
                    </span>
                  )}
                </div>
              </div>

              {/* Recipient */}
              <label className="wt-field">
                <span>{t("Recipient")}</span>
                <input
                  value={destination}
                  onChange={(e) => {
                    setDestination(e.target.value);
                    setReview(null);
                  }}
                  placeholder={t("Paste Solana address or choose a wallet")}
                  required
                />
              </label>

              {otherWallets.length > 0 && (
                <div className="wt-preset-chips">
                  {otherWallets.map((w) => (
                    <button
                      key={w.id}
                      type="button"
                      aria-pressed={
                        destination === w.publicKey || destination === w.handle
                      }
                      onClick={() => {
                        setDestination(w.publicKey);
                        setReview(null);
                      }}
                    >
                      {w.name}
                    </button>
                  ))}
                </div>
              )}

              {selectedAsset.kind === "spl" && (
                <label className="wt-toggle-row">
                  <span>
                    {t(
                      "Create recipient token account if needed (~0.00204 SOL)",
                    )}
                  </span>
                  <input
                    type="checkbox"
                    checked={createAta}
                    onChange={(e) => setCreateAta(e.target.checked)}
                  />
                </label>
              )}
            </>
          )}

          {mode === "swap" ? (
            <div className="wt-rail-btns">
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() =>
                  void onFetchSwapQuote({
                    inputMint: swapInMint.trim(),
                    outputMint: swapOutMint.trim(),
                    amountHuman: amount.trim(),
                    slippageBps: Number(slippageBps || "50"),
                  })
                    .then((q) => {
                      if (q) setQuote(q);
                    })
                    .catch((err) =>
                      setLocalError(
                        err instanceof Error
                          ? err.message
                          : t("Could not fetch quote"),
                      ),
                    )
                }
              >
                {t("Preview quote")}
              </button>
              <button type="submit" className="wt-btn-rose-sm" disabled={busy}>
                {t("Review swap")}
              </button>
            </div>
          ) : (
            <button type="submit" className="wt-btn-rose" disabled={busy}>
              {t("Review transfer")}
            </button>
          )}
        </form>

        {quote && mode === "swap" && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Route")}</span>
              <strong>{quote.routeHops?.join(" → ") || "Jupiter"}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Expected output")}</span>
              <strong className="f-mono">
                {`${quote.outAmountHuman} ${quote.outputSymbol}`}
              </strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Minimum received")}</span>
              <span className="f-mono">
                {`${quote.minOutAmountHuman} ${quote.outputSymbol}`}
              </span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Price impact")}</span>
              <span className="f-mono">{`${quote.priceImpactPct}%`}</span>
            </div>
          </div>
        )}

        {review && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Action")}</span>
              <strong>{operationLabel(review.operation)}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Amount")}</span>
              <strong className="f-mono">
                {`${review.amountHuman} ${review.symbol || "SOL"}`}
              </strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Recipient")}</span>
              <span className="f-mono">
                {resolveRecipientLabel(review.destination, wallets)}
              </span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Network fee")}</span>
              <span className="f-mono">
                {`${formatSolFromLamports(review.estimatedFeeLamports)} SOL`}
              </span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Simulation")}</span>
              <span
                className={`f-pill${review.simulationOk ? " is-ok" : " is-danger"}`}
              >
                {review.simulationOk ? t("Verified") : t("Failed")}
              </span>
            </div>
            {review.simulationError && (
              <div className="wt-notice-err">{review.simulationError}</div>
            )}
            <button
              type="button"
              className="wt-btn-rose"
              disabled={busy || !review.simulationOk}
              onClick={async () => {
                const ok = await onExecuteReview(review);
                if (ok) onClose();
              }}
            >
              {t(
                review.custody === "hardware_standard"
                  ? "Sign on Hardware"
                  : "Approve & Send",
              )}
            </button>
          </div>
        )}
      </div>
    </Dialog>
  );
}
