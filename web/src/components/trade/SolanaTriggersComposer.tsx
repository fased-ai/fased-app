import { useMemo, useState } from "react";
import { Shield } from "../../icons";
import { useUI } from "../../ui-preferences";
import { SOLANA_COMMON_TOKENS, type WalletBalanceResult } from "../../wallets";
import type {
  CreateSolanaTriggerRequest,
  SolanaTriggerEngine,
  SolanaTriggerKind,
} from "../../trade-engine";
import {
  SolanaTokenPicker,
  type SwapTokenChoice,
} from "../wallets/SolanaSwapComposer";

const SOL_MINT = "So11111111111111111111111111111111111111112";
const USDC_MINT = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v";

export function SolanaTriggersComposer({
  walletId,
  mode,
  balance,
  initialInputMint,
  initialOutputMint,
  busy = false,
  onCreateTrigger,
}: {
  walletId: string;
  mode: "limit" | "trailing_stop" | "oco" | "dca";
  balance?: WalletBalanceResult | null;
  initialInputMint?: string;
  initialOutputMint?: string;
  busy?: boolean;
  onCreateTrigger: (req: CreateSolanaTriggerRequest) => Promise<void> | void;
}) {
  const { t } = useUI();

  const heldChoices = useMemo<SwapTokenChoice[]>(() => {
    const out: SwapTokenChoice[] = [];
    if (balance) {
      out.push({
        mint: SOL_MINT,
        symbol: "SOL",
        name: "Solana",
        decimals: 9,
        logoUri: "/wen/sol-icon.svg",
        tokenProgram: "native",
        balanceHuman: balance.sol || "0",
        balanceNumeric: Number(balance.sol || "0") || 0,
        priceUsd: balance.solPriceUsd,
        valueUsd: balance.solValueUsd,
        verified: true,
      });
      for (const tok of balance.tokens ?? []) {
        out.push({
          mint: tok.mint,
          symbol: tok.symbol || tok.mint.slice(0, 6),
          name: tok.name || tok.symbol || tok.mint.slice(0, 6),
          decimals: tok.decimals || 6,
          logoUri: tok.logoUri,
          tokenProgram: tok.tokenProgram || "spl",
          balanceHuman: tok.amountHuman,
          balanceNumeric: Number(tok.amountHuman || "0") || 0,
          priceUsd: tok.priceUsd,
          valueUsd: tok.valueUsd,
          verified: tok.verified,
        });
      }
    }
    return out;
  }, [balance]);

  const pickDefault = (mint: string, fallback: string): SwapTokenChoice => {
    const target = mint || fallback;
    const held = heldChoices.find((x) => x.mint === target);
    if (held) return held;
    const common = SOLANA_COMMON_TOKENS.find((x) => x.mint === target);
    if (common) {
      return {
        mint: common.mint,
        symbol: common.symbol,
        name: common.symbol === "SOL" ? "Solana" : common.symbol,
        decimals: common.decimals,
        logoUri: common.mint === SOL_MINT ? "/wen/sol-icon.svg" : undefined,
        verified: true,
      };
    }
    return {
      mint: target,
      symbol: target.slice(0, 6),
      name: target.slice(0, 6),
      decimals: 6,
    };
  };

  const [payToken, setPayToken] = useState<SwapTokenChoice>(() =>
    pickDefault(
      initialInputMint ||
        (mode === "trailing_stop" || mode === "oco" ? SOL_MINT : USDC_MINT),
      USDC_MINT,
    ),
  );
  const [receiveToken, setReceiveToken] = useState<SwapTokenChoice>(() =>
    pickDefault(
      initialOutputMint ||
        (mode === "trailing_stop" || mode === "oco" ? USDC_MINT : SOL_MINT),
      SOL_MINT,
    ),
  );
  const [amount, setAmount] = useState("1");
  const [slippageBps, setSlippageBps] = useState(50);
  const [engine, setEngine] = useState<SolanaTriggerEngine>("local_sovereign");
  const [targetMode, setTargetMode] = useState<"price_usd" | "market_cap_usd">(
    "price_usd",
  );
  const [direction, setDirection] = useState<"below" | "above">("below");
  const [targetValue, setTargetValue] = useState("");
  const [trailPct, setTrailPct] = useState("5");
  const [entryPrice, setEntryPrice] = useState("");
  const [takeProfit, setTakeProfit] = useState("");
  const [stopLoss, setStopLoss] = useState("");
  const [slices, setSlices] = useState("4");
  const [intervalSec, setIntervalSec] = useState("3600");
  const [localError, setLocalError] = useState("");

  async function handleCreate() {
    setLocalError("");
    const amtNum = Number(amount);
    if (!Number.isFinite(amtNum) || amtNum <= 0) {
      setLocalError(t("Enter an amount greater than 0"));
      return;
    }
    if (payToken.mint === receiveToken.mint) {
      setLocalError(t("Choose two different tokens"));
      return;
    }
    let kind: SolanaTriggerKind = mode;
    const req: CreateSolanaTriggerRequest = {
      walletId,
      kind,
      engine: mode === "limit" ? engine : "local_sovereign",
      inputMint: payToken.mint,
      outputMint: receiveToken.mint,
      amountHuman: amount.trim(),
      slippageBps,
    };

    if (mode === "limit") {
      const v = Number(targetValue);
      if (!Number.isFinite(v) || v <= 0) {
        setLocalError(t("Enter a valid trigger target"));
        return;
      }
      req.direction = direction;
      req.targetMode =
        engine === "onchain_jupiter_v1" ? "price_usd" : targetMode;
      if (req.targetMode === "market_cap_usd") {
        req.targetMarketCapUsd = v;
      } else {
        req.targetPriceUsd = v;
      }
    } else if (mode === "trailing_stop") {
      const pct = Number(trailPct);
      if (!Number.isFinite(pct) || pct < 0.25 || pct > 50) {
        setLocalError(t("Trail percentage must be between 0.25% and 50%"));
        return;
      }
      req.trailBps = Math.round(pct * 100);
    } else if (mode === "oco") {
      const tp = Number(takeProfit);
      const sl = Number(stopLoss);
      const ep = Number(entryPrice);
      if (!Number.isFinite(tp) || tp <= 0 || !Number.isFinite(sl) || sl <= 0) {
        setLocalError(t("Enter both Take Profit and Stop Loss prices"));
        return;
      }
      if (sl >= tp) {
        setLocalError(t("Stop Loss must be below Take Profit"));
        return;
      }
      req.takeProfitPriceUsd = tp;
      req.stopLossPriceUsd = sl;
      if (Number.isFinite(ep) && ep > 0) {
        req.kind = "otoco";
        req.direction = direction;
        req.targetPriceUsd = ep;
      }
    } else if (mode === "dca") {
      const sl = Number.parseInt(slices, 10);
      const iv = Number.parseInt(intervalSec, 10);
      if (!Number.isFinite(sl) || sl < 2 || sl > 100) {
        setLocalError(t("Slices must be between 2 and 100"));
        return;
      }
      if (!Number.isFinite(iv) || iv < 60) {
        setLocalError(t("Interval must be at least 60 seconds"));
        return;
      }
      req.totalSlices = sl;
      req.intervalSeconds = iv;
    }

    try {
      await onCreateTrigger(req);
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Failed to arm trigger"),
      );
    }
  }

  return (
    <div
      className="wt-swap-composer is-compact"
      data-testid="solana-triggers-composer"
    >
      {mode === "limit" && (
        <div
          className="wt-seg-bar"
          role="group"
          aria-label={t("Trigger engine")}
        >
          <button
            type="button"
            className={engine === "local_sovereign" ? "is-selected" : ""}
            aria-pressed={engine === "local_sovereign"}
            onClick={() => setEngine("local_sovereign")}
          >
            {t("Local Sovereign")}
          </button>
          <button
            type="button"
            className={engine === "onchain_jupiter_v1" ? "is-selected" : ""}
            aria-pressed={engine === "onchain_jupiter_v1"}
            onClick={() => {
              setEngine("onchain_jupiter_v1");
              setTargetMode("price_usd");
            }}
          >
            {t("On-Chain Escrow")}
          </button>
        </div>
      )}

      <div className="wt-swap-box">
        <div className="wt-swap-box-head">
          <span className="wt-field-label">{t("Sell / Pay")}</span>
          {payToken.balanceHuman && (
            <span className="wt-wmeta-note f-mono">
              {`${payToken.balanceHuman} ${payToken.symbol}`}
            </span>
          )}
        </div>
        <div className="wt-swap-box-row">
          <SolanaTokenPicker
            label={t("Trigger pay token")}
            selected={payToken}
            heldChoices={heldChoices}
            walletId={walletId}
            onSelect={setPayToken}
          />
          <input
            aria-label={t("Trigger amount")}
            type="text"
            inputMode="decimal"
            className="wt-swap-num-input f-mono"
            placeholder="0.00"
            value={amount}
            onChange={(e) => setAmount(e.target.value)}
          />
        </div>
      </div>

      <div className="wt-swap-box">
        <div className="wt-swap-box-head">
          <span className="wt-field-label">{t("Buy / Receive")}</span>
          <div className="wt-swap-slip-group">
            {[10, 50, 100].map((bps) => (
              <button
                key={bps}
                type="button"
                className={`trade-mini-btn${slippageBps === bps ? " is-selected" : ""}`}
                onClick={() => setSlippageBps(bps)}
              >
                {`${bps / 100}%`}
              </button>
            ))}
          </div>
        </div>
        <div className="wt-swap-box-row">
          <SolanaTokenPicker
            label={t("Trigger receive token")}
            selected={receiveToken}
            heldChoices={heldChoices}
            walletId={walletId}
            onSelect={setReceiveToken}
          />
        </div>
      </div>

      {mode === "limit" && (
        <div className="wt-inline-fields">
          {engine === "local_sovereign" && (
            <div className="wt-chip-group">
              <button
                type="button"
                className={`trade-mini-btn${targetMode === "price_usd" ? " is-selected" : ""}`}
                onClick={() => setTargetMode("price_usd")}
              >
                {t("USD Price")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${targetMode === "market_cap_usd" ? " is-selected" : ""}`}
                onClick={() => setTargetMode("market_cap_usd")}
              >
                {t("Market Cap")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${direction === "below" ? " is-selected" : ""}`}
                onClick={() => setDirection("below")}
              >
                {"≤"}
              </button>
              <button
                type="button"
                className={`trade-mini-btn${direction === "above" ? " is-selected" : ""}`}
                onClick={() => setDirection("above")}
              >
                {"≥"}
              </button>
            </div>
          )}
          <label>
            <span>
              {targetMode === "market_cap_usd"
                ? t("Target market cap (USD)")
                : t("Target price (USD)")}
            </span>
            <input
              aria-label={t("Target trigger value")}
              type="number"
              step="any"
              min="0"
              placeholder={
                targetMode === "market_cap_usd" ? "100000000" : "150"
              }
              value={targetValue}
              onChange={(e) => setTargetValue(e.target.value)}
            />
          </label>
        </div>
      )}

      {mode === "trailing_stop" && (
        <div className="wt-inline-fields">
          <div className="wt-chip-group">
            {["2", "5", "10", "15"].map((p) => (
              <button
                key={p}
                type="button"
                className={`trade-mini-btn${trailPct === p ? " is-selected" : ""}`}
                onClick={() => setTrailPct(p)}
              >
                {`${p}%`}
              </button>
            ))}
          </div>
          <label>
            <span>{t("Trail drop (%)")}</span>
            <input
              aria-label={t("Trail drop (%)")}
              type="number"
              step="0.25"
              min="0.25"
              max="50"
              value={trailPct}
              onChange={(e) => setTrailPct(e.target.value)}
            />
          </label>
        </div>
      )}

      {mode === "oco" && (
        <div className="wt-inline-fields">
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Take Profit (USD)")}</span>
              <input
                aria-label={t("Take Profit (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="220"
                value={takeProfit}
                onChange={(e) => setTakeProfit(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Stop Loss (USD)")}</span>
              <input
                aria-label={t("Stop Loss (USD)")}
                type="number"
                step="any"
                min="0"
                placeholder="140"
                value={stopLoss}
                onChange={(e) => setStopLoss(e.target.value)}
              />
            </label>
          </div>
          <label>
            <span>{t("Entry price (optional OTOCO)")}</span>
            <input
              aria-label={t("Entry price (optional OTOCO)")}
              type="number"
              step="any"
              min="0"
              placeholder={t("Leave empty for immediate OCO")}
              value={entryPrice}
              onChange={(e) => setEntryPrice(e.target.value)}
            />
          </label>
        </div>
      )}

      {mode === "dca" && (
        <div className="wt-inline-fields">
          <div className="trade-ticket-pair">
            <label>
              <span>{t("Orders")}</span>
              <input
                aria-label={t("Orders")}
                type="number"
                min="2"
                max="100"
                value={slices}
                onChange={(e) => setSlices(e.target.value)}
              />
            </label>
            <label>
              <span>{t("Every")}</span>
              <select
                aria-label={t("Every")}
                value={intervalSec}
                onChange={(e) => setIntervalSec(e.target.value)}
              >
                <option value="300">{t("5 min")}</option>
                <option value="3600">{t("1 hour")}</option>
                <option value="14400">{t("4 hours")}</option>
                <option value="86400">{t("1 day")}</option>
                <option value="604800">{t("1 week")}</option>
              </select>
            </label>
          </div>
        </div>
      )}

      {localError && (
        <div className="wt-notice-err" role="alert">
          {localError}
        </div>
      )}

      <div className="wt-wmeta-note wt-swap-custody-note">
        <Shield size={12} aria-hidden="true" />
        <span>
          {engine === "onchain_jupiter_v1" && mode === "limit"
            ? t("Self-custodial Solana PDA escrow (works offline)")
            : t("Self-custodial local daemon · $0 edits · zero Privy vault")}
        </span>
      </div>

      <button
        type="button"
        className="wt-btn-rose"
        disabled={busy}
        onClick={() => void handleCreate()}
      >
        {mode === "limit"
          ? t("Arm limit order")
          : mode === "trailing_stop"
            ? t("Arm trailing stop")
            : mode === "oco"
              ? entryPrice.trim()
                ? t("Arm OTOCO bracket")
                : t("Arm OCO TP/SL")
              : t("Start recurring DCA")}
      </button>
    </div>
  );
}
