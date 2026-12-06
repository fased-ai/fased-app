import { useState, type FormEvent } from "react";
import { Globe2 } from "../../icons";
import { Dialog } from "../shared";
import type { WalletRPCStatus } from "../../wallets";
import { SolanaRpcPicker } from "./SolanaRpcPicker";
import {
  clearRpcSecrets,
  defaultRpcState,
  networkShortLabel,
  resolveRpcUrl,
  rpcProviderLabel,
  type RpcFieldState,
} from "./wallet-helpers";

export function GlobalRpcModal({
  defaultRpc,
  busy,
  t,
  onSave,
  onClose,
}: {
  defaultRpc: WalletRPCStatus | null;
  busy: boolean;
  t: (key: string) => string;
  onSave: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onClose: () => void;
}) {
  const [rpcState, setRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState("mainnet-beta", "custom"),
  );
  const [fallbackRpc, setFallbackRpc] = useState("");
  const [localError, setLocalError] = useState("");

  function handleClose() {
    setRpcState((prev) => clearRpcSecrets(prev));
    setFallbackRpc("");
    setLocalError("");
    onClose();
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setLocalError("");
    const primary = resolveRpcUrl(rpcState);
    if (!primary) {
      setLocalError(t("Enter a Helius API key or Solana RPC URL"));
      return;
    }
    const saved = await onSave(primary, fallbackRpc.trim());
    if (saved) {
      handleClose();
    }
  }

  return (
    <Dialog title={t("Workspace Solana RPC")} onClose={handleClose}>
      <form className="wt-form-stack" onSubmit={(e) => void handleSubmit(e)}>
        {defaultRpc?.configured && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Current")}</span>
              <strong>
                {rpcProviderLabel(defaultRpc.host)}
                {defaultRpc.cluster
                  ? ` · ${networkShortLabel(defaultRpc.cluster)}`
                  : ""}
              </strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("RPC endpoint")}</span>
              <code className="f-mono">{defaultRpc.host}</code>
            </div>
            {defaultRpc.fallbackHost && (
              <div className="wt-review-kv">
                <span>{t("Backup RPC")}</span>
                <code className="f-mono">{defaultRpc.fallbackHost}</code>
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

        <button type="submit" className="wt-btn-rose" disabled={busy}>
          <Globe2 size={15} aria-hidden="true" />
          <span>{t("Save for all wallets")}</span>
        </button>
      </form>
    </Dialog>
  );
}
