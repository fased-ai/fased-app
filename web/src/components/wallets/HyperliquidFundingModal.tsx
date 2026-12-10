import { useState, type FormEvent } from "react";
import { Dialog } from "../shared";
import { useUI } from "../../ui-preferences";
import {
  executeHyperliquidArbitrumDeposit,
  executeHyperliquidUsdClassTransfer,
  executeHyperliquidWithdraw,
  type CoreRequestOnly,
  type VenueAccountPublic,
} from "../../wallets";

export type HyperliquidFundingTab = "transfer" | "deposit" | "withdraw";

interface BrowserEthereumProvider {
  request: (args: { method: string; params?: unknown[] }) => Promise<unknown>;
}

export async function requestBrowserEvmAccount(
  network: string | undefined,
): Promise<{ eth: BrowserEthereumProvider; signerAddr: string }> {
  const eth = (window as unknown as { ethereum?: BrowserEthereumProvider })
    .ethereum;
  if (!eth || typeof eth.request !== "function") {
    throw new Error("No browser EVM wallet detected");
  }
  const accounts = (await eth.request({
    method: "eth_requestAccounts",
  })) as string[];
  const signerAddr = accounts?.[0];
  if (!signerAddr) {
    throw new Error("No account connected in browser wallet");
  }
  const targetChainHex =
    (network || "").toLowerCase() === "testnet" ? "0x66eee" : "0xa4b1";
  try {
    await eth.request({
      method: "wallet_switchEthereumChain",
      params: [{ chainId: targetChainHex }],
    });
  } catch {
    // Allow user-controlled wallet prompt if chain is not added yet.
  }
  return { eth, signerAddr };
}

function splitEip712Sig(sigHex: string): { r: string; s: string; v: number } {
  const clean = sigHex.startsWith("0x") ? sigHex.slice(2) : sigHex;
  if (clean.length < 130) {
    throw new Error("Malformed EIP-712 signature from browser wallet");
  }
  const r = "0x" + clean.slice(0, 64);
  const s = "0x" + clean.slice(64, 128);
  let v = parseInt(clean.slice(128, 130), 16);
  if (v < 27) v += 27;
  return { r, s, v };
}

export function HyperliquidFundingModal({
  core,
  account,
  initialTab = "transfer",
  runWithStepUp,
  onCompleted,
  onClose,
}: {
  core: CoreRequestOnly;
  account: VenueAccountPublic;
  initialTab?: HyperliquidFundingTab;
  runWithStepUp: <T>(
    action: string,
    walletId: string,
    summary: { label: string; value: string; mono?: boolean }[],
    fn: (tok?: string) => Promise<T>,
  ) => Promise<T | null>;
  onCompleted?: (message: string) => void;
  onClose: () => void;
}) {
  const { t } = useUI();
  const [tab, setTab] = useState<HyperliquidFundingTab>(initialTab);
  const [amount, setAmount] = useState(initialTab === "deposit" ? "10" : "50");
  const [toPerp, setToPerp] = useState(true);
  const [useLocalWallet, setUseLocalWallet] = useState(true);
  const [allowCustomDest, setAllowCustomDest] = useState(false);
  const [destination, setDestination] = useState(account.mainAddress || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [statusMsg, setStatusMsg] = useState("");

  const isTestnet = (account.network || "").toLowerCase() === "testnet";
  const chainLabel = isTestnet ? "Arbitrum Sepolia" : "Arbitrum One";
  const mainAddr = account.mainAddress || "";

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setStatusMsg("");
    const amt = amount.trim();
    const numAmt = Number(amt);
    if (!Number.isFinite(numAmt) || numAmt <= 0) {
      setError(t("Enter a valid positive USDC amount"));
      return;
    }

    setBusy(true);
    try {
      if (tab === "transfer") {
        if (useLocalWallet) {
          const res = await runWithStepUp(
            "evm-sign",
            account.id,
            [
              { label: t("Action"), value: t("Perp ↔ Spot Transfer") },
              {
                label: t("Direction"),
                value: toPerp ? t("Spot → Perp") : t("Perp → Spot"),
              },
              { label: t("Amount"), value: `${amt} USDC`, mono: true },
            ],
            (tok) =>
              executeHyperliquidUsdClassTransfer(
                core,
                account.id,
                { amount: amt, toPerp, useLocalWallet: true },
                tok,
              ),
          );
          if (!res) return;
          const msg = `${t("Transferred")} ${amt} USDC (${toPerp ? "Spot → Perp" : "Perp → Spot"})`;
          setStatusMsg(msg);
          onCompleted?.(msg);
          return;
        }
        const prep = await executeHyperliquidUsdClassTransfer(
          core,
          account.id,
          { amount: amt, toPerp, useLocalWallet: false },
        );
        if (!prep.typedData || !prep.nonce) {
          throw new Error(t("Could not prepare EIP-712 transfer payload"));
        }
        const { eth, signerAddr } = await requestBrowserEvmAccount(
          account.network,
        );
        const sigHex = (await eth.request({
          method: "eth_signTypedData_v4",
          params: [signerAddr, JSON.stringify(prep.typedData)],
        })) as string;
        const { r, s, v } = splitEip712Sig(sigHex);
        await executeHyperliquidUsdClassTransfer(core, account.id, {
          amount: amt,
          toPerp,
          nonce: prep.nonce,
          r,
          s,
          v,
        });
        const msg = `${t("Transferred")} ${amt} USDC (${toPerp ? "Spot → Perp" : "Perp → Spot"})`;
        setStatusMsg(msg);
        onCompleted?.(msg);
        return;
      }

      if (tab === "deposit") {
        if (numAmt < 5) {
          setError(t("Minimum Arbitrum Bridge2 deposit is 5 USDC"));
          return;
        }
        if (useLocalWallet) {
          const res = await runWithStepUp(
            "evm-send",
            account.id,
            [
              { label: t("Action"), value: `${t("Deposit")} (${chainLabel})` },
              { label: t("Amount"), value: `${amt} USDC`, mono: true },
              {
                label: t("Account"),
                value: mainAddr || account.name,
                mono: true,
              },
            ],
            (tok) =>
              executeHyperliquidArbitrumDeposit(
                core,
                account.id,
                { amount: amt, useLocalWallet: true, dryRun: false },
                tok,
              ),
          );
          if (!res) return;
          const msg = `${t("Deposited")} ${amt} USDC via ${chainLabel}${res.txHash ? ` (${res.txHash.slice(0, 10)}…)` : ""}`;
          setStatusMsg(msg);
          onCompleted?.(msg);
          return;
        }
        const prep = await executeHyperliquidArbitrumDeposit(core, account.id, {
          amount: amt,
          useLocalWallet: false,
        });
        if (!prep.calldata || !prep.usdcContract) {
          throw new Error(t("Could not prepare Arbitrum deposit transaction"));
        }
        const { eth, signerAddr } = await requestBrowserEvmAccount(
          account.network,
        );
        const txHash = (await eth.request({
          method: "eth_sendTransaction",
          params: [
            {
              from: signerAddr,
              to: prep.usdcContract,
              data: prep.calldata,
              value: "0x0",
            },
          ],
        })) as string;
        const msg = `${t("Deposit submitted on")} ${chainLabel}${txHash ? ` (${txHash.slice(0, 10)}…)` : ""}`;
        setStatusMsg(msg);
        onCompleted?.(msg);
        return;
      }

      // tab === "withdraw" (Hyperliquid L1 withdraw3, Main-owner-only)
      if (numAmt < 2) {
        setError(t("Minimum L1 withdraw is 2 USDC (covers $1 fee)"));
        return;
      }
      const targetDest = allowCustomDest ? destination.trim() : mainAddr.trim();
      if (!targetDest) {
        setError(t("Main 0x address is required"));
        return;
      }
      if (useLocalWallet) {
        const res = await runWithStepUp(
          "evm-sign",
          account.id,
          [
            { label: t("Action"), value: t("Hyperliquid L1 Withdraw") },
            { label: t("Amount"), value: `${amt} USDC`, mono: true },
            { label: t("Destination"), value: targetDest, mono: true },
          ],
          (tok) =>
            executeHyperliquidWithdraw(
              core,
              account.id,
              {
                amount: amt,
                destination: targetDest,
                allowCustomDestination: allowCustomDest,
                useLocalWallet: true,
              },
              tok,
            ),
        );
        if (!res) return;
        const msg = `${t("Withdraw submitted")}: ${amt} USDC → ${targetDest.slice(0, 8)}…${targetDest.slice(-4)}`;
        setStatusMsg(msg);
        onCompleted?.(msg);
        return;
      }
      const prep = await executeHyperliquidWithdraw(core, account.id, {
        amount: amt,
        destination: targetDest,
        allowCustomDestination: allowCustomDest,
        useLocalWallet: false,
      });
      if (!prep.typedData || !prep.timeMs) {
        throw new Error(t("Could not prepare EIP-712 withdraw payload"));
      }
      const { eth, signerAddr } = await requestBrowserEvmAccount(
        account.network,
      );
      const sigHex = (await eth.request({
        method: "eth_signTypedData_v4",
        params: [signerAddr, JSON.stringify(prep.typedData)],
      })) as string;
      const { r, s, v } = splitEip712Sig(sigHex);
      await executeHyperliquidWithdraw(core, account.id, {
        amount: amt,
        destination: targetDest,
        allowCustomDestination: allowCustomDest,
        timeMs: prep.timeMs,
        r,
        s,
        v,
      });
      const msg = `${t("Withdraw submitted")}: ${amt} USDC → ${targetDest.slice(0, 8)}…${targetDest.slice(-4)}`;
      setStatusMsg(msg);
      onCompleted?.(msg);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Hyperliquid action failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      title={`${account.name} · ${t("Funding")}`}
      onClose={onClose}
      className="wt-modal-compact"
    >
      <div
        className="f-seg"
        role="tablist"
        aria-label={t("Hyperliquid funding")}
        style={{ marginBottom: 12 }}
      >
        <button
          type="button"
          role="tab"
          aria-selected={tab === "transfer"}
          aria-pressed={tab === "transfer"}
          data-testid="hl-fund-tab-transfer"
          onClick={() => {
            setTab("transfer");
            setError("");
            setStatusMsg("");
          }}
        >
          {t("Perp ↔ Spot")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === "deposit"}
          aria-pressed={tab === "deposit"}
          data-testid="hl-fund-tab-deposit"
          onClick={() => {
            setTab("deposit");
            if (Number(amount) < 5) setAmount("10");
            setError("");
            setStatusMsg("");
          }}
        >
          {t("Deposit")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === "withdraw"}
          aria-pressed={tab === "withdraw"}
          data-testid="hl-fund-tab-withdraw"
          onClick={() => {
            setTab("withdraw");
            setError("");
            setStatusMsg("");
          }}
        >
          {t("Withdraw")}
        </button>
      </div>

      <form
        className="wt-wform"
        onSubmit={(e) => void handleSubmit(e)}
        data-testid="hl-funding-form"
      >
        {tab === "transfer" && (
          <div className="f-seg" role="group" aria-label={t("Direction")}>
            <button
              type="button"
              aria-pressed={toPerp}
              onClick={() => setToPerp(true)}
            >
              {t("Spot → Perp")}
            </button>
            <button
              type="button"
              aria-pressed={!toPerp}
              onClick={() => setToPerp(false)}
            >
              {t("Perp → Spot")}
            </button>
          </div>
        )}

        <label className="wt-field">
          <span>
            {t("Amount")} (USDC)
            {tab === "deposit"
              ? ` · ≥ 5 USDC (${chainLabel})`
              : tab === "withdraw"
                ? ` · ≥ 2 USDC ($1 ${t("fee")})`
                : ""}
          </span>
          <input
            type="text"
            inputMode="decimal"
            value={amount}
            data-testid="hl-funding-amount-input"
            onChange={(e) => setAmount(e.target.value)}
            required
          />
        </label>

        {tab === "deposit" && (
          <div className="wt-kv-rows">
            <div className="wt-kv-row">
              <span>{t("Network")}</span>
              <span className="mono">{chainLabel}</span>
            </div>
            <div className="wt-kv-row">
              <span>{t("Credit Account")}</span>
              <span className="mono">
                {mainAddr
                  ? `${mainAddr.slice(0, 8)}…${mainAddr.slice(-6)}`
                  : "—"}
              </span>
            </div>
          </div>
        )}

        {tab === "withdraw" && (
          <>
            <label className="wt-field">
              <span>{t("Destination 0x Address")}</span>
              <input
                type="text"
                value={allowCustomDest ? destination : mainAddr}
                readOnly={!allowCustomDest}
                data-testid="hl-withdraw-dest-input"
                onChange={(e) => setDestination(e.target.value)}
                required
              />
            </label>
            <label
              className="settings-modal-check-row"
              style={{ marginTop: -2 }}
            >
              <input
                type="checkbox"
                checked={allowCustomDest}
                data-testid="hl-withdraw-custom-dest-toggle"
                onChange={(e) => {
                  const next = e.target.checked;
                  setAllowCustomDest(next);
                  if (!next) setDestination(mainAddr);
                }}
              />
              <span>{t("Withdraw to a different 0x address")}</span>
            </label>
          </>
        )}

        <label className="settings-modal-check-row">
          <input
            type="checkbox"
            checked={useLocalWallet}
            data-testid="hl-funding-local-wallet-toggle"
            onChange={(e) => setUseLocalWallet(e.target.checked)}
          />
          <span>{t("Sign with local Custody EVM wallet (Main 0x)")}</span>
        </label>

        {error && (
          <p
            className="wt-neg"
            role="alert"
            style={{ margin: 0, fontSize: 12 }}
          >
            {error}
          </p>
        )}
        {statusMsg && (
          <p
            className="wt-pos"
            role="status"
            style={{ margin: 0, fontSize: 12 }}
          >
            {statusMsg}
          </p>
        )}

        <div className="wt-wform-actions">
          <button
            type="button"
            className="secondary"
            disabled={busy}
            onClick={onClose}
          >
            {t("Close")}
          </button>
          <button
            type="submit"
            className="primary"
            disabled={busy}
            data-testid="hl-funding-submit-btn"
          >
            {busy
              ? t("Submitting…")
              : tab === "transfer"
                ? t("Transfer USDC")
                : tab === "deposit"
                  ? t("Deposit USDC")
                  : t("Withdraw USDC")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
