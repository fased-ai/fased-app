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
  formatEndpointUrl,
  resolveRpcUrl,
  rpcBackupError,
  normalizeClusterChoice,
  type RpcFieldState,
} from "./wallet-helpers";

export function WalletRpcTab({
  compact = false,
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
  compact?: boolean;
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
    defaultRpcState(normalizeClusterChoice(wallet.rpc?.cluster), "custom"),
  );
  const [localError, setLocalError] = useState("");

  useEffect(() => {
    setRpcState(
      defaultRpcState(normalizeClusterChoice(wallet.rpc?.cluster), "custom"),
    );
    setLocalError("");
  }, [wallet.id, wallet.rpc.version, wallet.rpc.cluster]);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const primary = resolveRpcUrl(rpcState);
    const keepPrimary =
      !primary &&
      wallet.rpc.configured &&
      (rpcState.backupUrl?.trim() ||
        (wallet.rpc.fallbackHost && rpcState.removeBackup));
    if (!primary && !keepPrimary) {
      setLocalError(t("Enter an RPC URL"));
      return;
    }
    const backupError = rpcBackupError(
      rpcState,
      wallet.rpc?.fallbackHost,
      wallet.rpc.host,
    );
    if (backupError) {
      setLocalError(t(backupError));
      return;
    }
    const saved = await onSaveRpc(
      keepPrimary ? "keep-primary" : primary,
      rpcState.backupUrl?.trim() ?? "",
    );
    if (saved) {
      setRpcState((prev) => clearRpcSecrets(prev));
    }
  }

  const latency = balance?.latencyMs ?? wallet.rpc.latencyMs;
  const usingDefault = Boolean(wallet.rpc.usingDefaultRpc);

  const inner = (
    <>
      <div className="wt-wcard-head">
        <div className="wt-wcard-title">
          {!compact && <Globe2 size={15} aria-hidden="true" />}
          {!compact && <h3>{t("RPC")}</h3>}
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
          <span className="wt-wmeta-note">{t("Endpoint")}</span>
          <code className="f-mono">{formatEndpointUrl(wallet.rpc.host)}</code>
        </div>
        {wallet.rpc.fallbackHost && (
          <div className="wt-hairline-row">
            <span>{t("Backup RPC")}</span>
            <code className="f-mono">
              {formatEndpointUrl(wallet.rpc.fallbackHost)}
            </code>
          </div>
        )}
        {wallet.rpc.cluster ? (
          <div className="wt-hairline-row">
            <span className="wt-wmeta-note">{t("Network")}</span>
            <strong>
              {wallet.rpc.cluster === "devnet"
                ? "Solana Devnet"
                : wallet.rpc.cluster === "mainnet-beta"
                  ? "Solana Mainnet"
                  : t("Solana")}
            </strong>
          </div>
        ) : null}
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
            required={!wallet.rpc.configured}
            urlLabel={
              wallet.rpc.configured
                ? "Primary RPC URL (leave blank to keep current)"
                : "RPC URL"
            }
            backupHost={wallet.rpc?.fallbackHost ?? ""}
          />

          <div className="wt-wcard-foot">
            <span />
            <button type="submit" className="wt-btn-rose-sm" disabled={busy}>
              {t("Save RPC")}
            </button>
          </div>
        </form>
      </details>
    </>
  );

  if (compact) {
    return <div className="wt-form-stack">{inner}</div>;
  }

  return (
    <div className="wt-wtab-stack">
      <section className="wt-wcard" aria-label={t("Active RPC connection")}>
        {inner}
      </section>
    </div>
  );
}
