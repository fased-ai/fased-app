import { useState, type FormEvent } from "react";
import { Globe2 } from "../../icons";
import { Dialog } from "../shared";
import type { CoreRequestOnly, WalletRPCStatus } from "../../wallets";
import type { RunWithStepUpFn } from "./useWalletActions";
import { HeliusSettings } from "./HeliusSettings";
import { ServiceQuotasSection } from "../ServiceQuotasSection";
import { SolanaRpcPicker } from "./SolanaRpcPicker";
import {
  clearRpcSecrets,
  defaultRpcState,
  formatEndpointUrl,
  isPublicSolanaRpc,
  resolveRpcUrl,
  rpcBackupError,
  normalizeClusterChoice,
  type RpcFieldState,
} from "./wallet-helpers";

export function GlobalRpcModal({
  core,
  defaultRpc,
  busy,
  runWithStepUp,
  t,
  onSave,
  onClose,
}: {
  core?: CoreRequestOnly;
  defaultRpc: WalletRPCStatus | null;
  busy: boolean;
  runWithStepUp: RunWithStepUpFn;
  t: (key: string) => string;
  onSave: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onClose: () => void;
}) {
  const [rpcState, setRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState(normalizeClusterChoice(defaultRpc?.cluster), "custom"),
  );
  const [localError, setLocalError] = useState("");
  function handleClose() {
    setRpcState((prev) => clearRpcSecrets(prev));
    setLocalError("");
    onClose();
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const primary = resolveRpcUrl(rpcState);
    if (!primary) {
      setLocalError(t("Enter an RPC URL"));
      return;
    }
    const backupError = rpcBackupError(rpcState, defaultRpc?.fallbackHost);
    if (backupError) {
      setLocalError(t(backupError));
      return;
    }
    const saved = await onSave(primary, rpcState.backupUrl?.trim() ?? "");
    if (saved) {
      handleClose();
    }
  }

  return (
    <Dialog title={t("Default RPC")} onClose={handleClose}>
      <div className="wt-form-stack">
        <form className="wt-form-stack" onSubmit={(e) => void handleSubmit(e)}>
          {defaultRpc?.configured && (
            <div className="wt-review-box">
              <div className="wt-review-kv">
                <span>{t("Endpoint")}</span>
                <code className="f-mono">
                  {formatEndpointUrl(defaultRpc.host)}
                </code>
              </div>
              {defaultRpc.fallbackHost && (
                <div className="wt-review-kv">
                  <span>{t("Backup RPC")}</span>
                  <code className="f-mono">
                    {formatEndpointUrl(defaultRpc.fallbackHost)}
                  </code>
                </div>
              )}
              {defaultRpc.cluster ? (
                <div className="wt-review-kv">
                  <span>{t("Network")}</span>
                  <strong>
                    {defaultRpc.cluster === "devnet"
                      ? "Solana Devnet"
                      : defaultRpc.cluster === "mainnet-beta"
                        ? "Solana Mainnet"
                        : t("Solana")}
                  </strong>
                </div>
              ) : null}
              {isPublicSolanaRpc(defaultRpc.host) && (
                <div className="wt-notice-warn" role="status">
                  {t(
                    "Public RPC is rate-limited. Add a private RPC for reliable mining & swaps.",
                  )}
                </div>
              )}
            </div>
          )}

          {localError && (
            <div className="wt-notice-err" role="alert">
              {localError}
            </div>
          )}

          <SolanaRpcPicker
            state={rpcState}
            onChange={setRpcState}
            t={t}
            urlLabel="RPC URL"
            backupHost={defaultRpc?.fallbackHost ?? ""}
          />

          <button type="submit" className="wt-btn-rose" disabled={busy}>
            <Globe2 size={15} aria-hidden="true" />
            <span>{t("Save for all wallets")}</span>
          </button>
        </form>

        {core && (
          <>
            <ServiceQuotasSection
              core={core}
              category="data_api"
              serviceIds={["helius"]}
              compact
              t={t}
            />

            <details className="wt-wadv">
              <summary>{t("Helius Billing Sync")}</summary>
              <HeliusSettings
                core={core}
                runWithStepUp={runWithStepUp}
                t={t}
                busy={busy}
                inline
              />
            </details>
          </>
        )}
      </div>
    </Dialog>
  );
}
