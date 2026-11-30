import { useEffect, useState, type FormEvent } from "react";
import { Globe2, RefreshCw } from "../../icons";
import type {
  SolanaWallet,
  WalletBalanceResult,
  WalletRPCStatus,
} from "../../wallets";
import { SolanaRpcPicker } from "./SolanaRpcPicker";
import {
  clearRpcSecrets,
  defaultRpcState,
  resolveRpcUrl,
  rpcProviderLabel,
  type RpcFieldState,
} from "./wallet-helpers";

export function WalletRpcTab({
  wallet,
  defaultRpc,
  balance,
  busy,
  t,
  onSaveRpc,
  onResetToDefaultRpc,
  onOpenGlobalRpc,
  onTestConnection,
}: {
  wallet: SolanaWallet;
  defaultRpc?: WalletRPCStatus | null;
  balance?: WalletBalanceResult;
  busy: boolean;
  t: (key: string) => string;
  onSaveRpc: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onResetToDefaultRpc?: () => Promise<boolean>;
  onOpenGlobalRpc?: () => void;
  onTestConnection: () => Promise<void>;
}) {
  const [rpcState, setRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "helius"),
  );
  const [fallbackRpc, setFallbackRpc] = useState("");
  const [localError, setLocalError] = useState("");

  useEffect(() => {
    setRpcState(defaultRpcState("mainnet-beta", "helius"));
    setFallbackRpc("");
    setLocalError("");
  }, [wallet.id, wallet.rpc.version]);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const primary = resolveRpcUrl(rpcState);
    if (!primary) {
      setLocalError(t("Enter a Helius API key or Solana RPC URL"));
      return;
    }
    const fb = fallbackRpc.trim();
    const saved = await onSaveRpc(primary, fb);
    if (saved) {
      setRpcState((prev) => clearRpcSecrets(prev));
      setFallbackRpc("");
    }
  }

  const latency = balance?.latencyMs ?? wallet.rpc.latencyMs;
  const usingDefault = Boolean(wallet.rpc.usingDefaultRpc);

  return (
    <div className="wt-wtab-stack">
      <section className="wt-wcard" aria-label={t("Active RPC connection")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <Globe2 size={15} aria-hidden="true" />
            <h3>{t("Current Connection")}</h3>
            <span className="f-pill is-ok">
              {usingDefault
                ? t("Workspace RPC")
                : wallet.rpc.configured
                  ? t("Dedicated override")
                  : t("Not set")}
            </span>
          </div>
          <div className="wt-wcard-actions">
            {usingDefault && onOpenGlobalRpc && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={onOpenGlobalRpc}
              >
                {t("Configure Workspace RPC")}
              </button>
            )}
            {!usingDefault && defaultRpc?.configured && onResetToDefaultRpc && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => void onResetToDefaultRpc()}
              >
                {t("Use Workspace RPC")}
              </button>
            )}
            <button
              type="button"
              className="wt-btn-soft"
              disabled={busy}
              onClick={() => void onTestConnection()}
            >
              <RefreshCw size={12} aria-hidden="true" />
              <span>{t("Test connection")}</span>
            </button>
          </div>
        </div>

        <div className="wt-hairline-table">
          <div className="wt-hairline-row">
            <span className="wt-wmeta-note">{t("Provider")}</span>
            <strong>{rpcProviderLabel(wallet.rpc.host)}</strong>
          </div>
          <div className="wt-hairline-row">
            <span className="wt-wmeta-note">{t("RPC endpoint")}</span>
            <code className="f-mono">{wallet.rpc.host || "—"}</code>
          </div>
          {wallet.rpc.fallbackHost && (
            <div className="wt-hairline-row">
              <span className="wt-wmeta-note">{t("Backup RPC")}</span>
              <code className="f-mono">{wallet.rpc.fallbackHost}</code>
            </div>
          )}
          {latency ? (
            <div className="wt-hairline-row">
              <span className="wt-wmeta-note">{t("Latency")}</span>
              <span className="f-mono">{`${latency} ms`}</span>
            </div>
          ) : null}
        </div>
      </section>

      <section className="wt-wcard" aria-label={t("Update RPC")}>
        <div className="wt-wcard-head">
          <div className="wt-wcard-title">
            <h3>{t("Per-Wallet RPC Override")}</h3>
          </div>
        </div>

        <form className="wt-form-stack" onSubmit={(e) => void handleSubmit(e)}>
          {localError && <div className="wt-notice-err">{localError}</div>}

          <SolanaRpcPicker
            state={rpcState}
            onChange={setRpcState}
            t={t}
            urlLabel="RPC URL"
          />

          <details className="wt-wadv">
            <summary>{t("Backup RPC (optional)")}</summary>
            <div className="wt-form-stack wt-wadv-body">
              <label className="wt-field">
                <span>{t("Backup RPC URL")}</span>
                <input
                  type="password"
                  autoComplete="off"
                  spellCheck={false}
                  value={fallbackRpc}
                  onChange={(e) => setFallbackRpc(e.target.value)}
                  placeholder="https://..."
                />
              </label>
            </div>
          </details>

          <div className="wt-wcard-foot">
            <span className="wt-wmeta-note">
              {t("Encrypted inside signer")}
            </span>
            <button type="submit" className="wt-btn-rose-sm" disabled={busy}>
              {t("Save RPC")}
            </button>
          </div>
        </form>
      </section>
    </div>
  );
}
