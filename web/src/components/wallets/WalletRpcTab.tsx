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
  networkShortLabel,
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
    defaultRpcState("mainnet-beta", "custom"),
  );
  const [localError, setLocalError] = useState("");

  useEffect(() => {
    setRpcState(defaultRpcState("mainnet-beta", "custom"));
    setLocalError("");
  }, [wallet.id, wallet.rpc.version]);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const primary = resolveRpcUrl(rpcState);
    if (!primary) {
      setLocalError(t("Enter a Solana RPC URL"));
      return;
    }
    const saved = await onSaveRpc(primary, "");
    if (saved) {
      setRpcState((prev) => clearRpcSecrets(prev));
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
            <h3>{t("Solana RPC")}</h3>
            <span className="f-pill is-ok">
              {usingDefault
                ? t("Default")
                : wallet.rpc.configured
                  ? t("Custom")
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
                {t("Edit")}
              </button>
            )}
            {!usingDefault && defaultRpc?.configured && onResetToDefaultRpc && (
              <button
                type="button"
                className="wt-btn-soft"
                disabled={busy}
                onClick={() => void onResetToDefaultRpc()}
              >
                {t("Use default RPC")}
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
            <strong>
              {rpcProviderLabel(wallet.rpc.host)}
              {wallet.rpc.cluster
                ? ` · ${networkShortLabel(wallet.rpc.cluster)}`
                : ""}
            </strong>
          </div>
          <div className="wt-hairline-row">
            <span className="wt-wmeta-note">{t("Endpoint")}</span>
            <code className="f-mono">{wallet.rpc.host || "—"}</code>
          </div>
          {latency ? (
            <div className="wt-hairline-row">
              <span className="wt-wmeta-note">{t("Latency")}</span>
              <span className="f-mono">{`${latency} ms`}</span>
            </div>
          ) : null}
        </div>

        <details className="wt-wadv">
          <summary>{t("Override RPC")}</summary>
          <form
            className="wt-form-stack wt-wadv-body"
            onSubmit={(e) => void handleSubmit(e)}
          >
            {localError && <div className="wt-notice-err">{localError}</div>}

            <SolanaRpcPicker
              state={rpcState}
              onChange={setRpcState}
              t={t}
              urlLabel="Solana RPC"
            />

            <div className="wt-wcard-foot">
              <span />
              <button type="submit" className="wt-btn-rose-sm" disabled={busy}>
                {t("Save RPC")}
              </button>
            </div>
          </form>
        </details>
      </section>
    </div>
  );
}
