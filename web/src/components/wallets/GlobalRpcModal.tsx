import { useEffect, useState, type FormEvent } from "react";
import { Globe2, RefreshCw } from "../../icons";
import { Dialog } from "../shared";
import {
  fetchHeliusAdminUsage,
  saveHeliusAdminCredentials,
  type CoreRequestOnly,
  type HeliusUsageReport,
  type WalletRPCStatus,
} from "../../wallets";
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

type StepUpRunner = (
  action: string,
  walletId: string,
  fn: (stepUpToken?: string) => Promise<void>,
  initialToken?: string,
  bindingDigest?: string,
  summary?: { label: string; value: string; mono?: boolean }[],
) => Promise<boolean>;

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
  runWithStepUp?: StepUpRunner;
  t: (key: string) => string;
  onSave: (primaryUrl: string, fallbackUrl: string) => Promise<boolean>;
  onClose: () => void;
}) {
  const [rpcState, setRpcState] = useState<RpcFieldState>(() =>
    defaultRpcState(normalizeClusterChoice(defaultRpc?.cluster), "custom"),
  );
  const [localError, setLocalError] = useState("");
  const [heliusUsage, setHeliusUsage] = useState<HeliusUsageReport | null>(
    null,
  );
  const [heliusLoading, setHeliusLoading] = useState(false);
  const [projectId, setProjectId] = useState("");
  const [adminKey, setAdminKey] = useState("");

  const coreRequest = core?.request;
  useEffect(() => {
    if (!coreRequest) return;
    let cancelled = false;
    setHeliusLoading(true);
    void fetchHeliusAdminUsage({ request: coreRequest })
      .then((res) => {
        if (!cancelled) setHeliusUsage(res);
      })
      .catch(() => {})
      .finally(() => {
        if (!cancelled) setHeliusLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [coreRequest]);

  function handleClose() {
    setRpcState((prev) => clearRpcSecrets(prev));
    setProjectId("");
    setAdminKey("");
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

  async function refreshHeliusUsage() {
    if (!core) return;
    setHeliusLoading(true);
    try {
      setHeliusUsage(await fetchHeliusAdminUsage(core));
    } catch {
      // keep existing error notice clean
    } finally {
      setHeliusLoading(false);
    }
  }

  async function handleSaveHeliusAdmin() {
    if (!core) return;
    const pid = projectId.trim();
    const key = adminKey.trim();
    const run = async (stepUpToken?: string) => {
      const next = await saveHeliusAdminCredentials(
        core,
        pid,
        key,
        stepUpToken,
      );
      setHeliusUsage(next);
      setProjectId("");
      setAdminKey("");
    };
    try {
      if (runWithStepUp) {
        await runWithStepUp("rpc", "helius-usage", run);
      } else {
        await run();
      }
    } catch (err) {
      setLocalError(
        err instanceof Error ? err.message : t("Could not update RPC"),
      );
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
              <div className="wt-form-stack wt-wadv-body">
                {heliusUsage?.configured ? (
                  <div className="wt-review-box">
                    <div className="wt-review-kv">
                      <span>{t("Project")}</span>
                      <span className="f-mono">
                        {heliusUsage.projectIdMasked}
                        {heliusUsage.plan ? ` · ${heliusUsage.plan}` : ""}
                      </span>
                    </div>
                    {typeof heliusUsage.creditsLimit === "number" && (
                      <div className="wt-review-kv">
                        <span>{t("Credits")}</span>
                        <span className="f-mono">
                          {`${(heliusUsage.creditsUsed ?? 0).toLocaleString()} / ${heliusUsage.creditsLimit.toLocaleString()}`}
                        </span>
                      </div>
                    )}
                    {heliusUsage.cycleStart && heliusUsage.cycleEnd && (
                      <div className="wt-review-kv">
                        <span>{t("Cycle")}</span>
                        <span className="f-mono">
                          {`${heliusUsage.cycleStart} → ${heliusUsage.cycleEnd}`}
                        </span>
                      </div>
                    )}
                    {heliusUsage.error && (
                      <div className="wt-notice-err">{heliusUsage.error}</div>
                    )}
                    <div className="wt-rail-btns">
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={heliusLoading}
                        onClick={() => void refreshHeliusUsage()}
                      >
                        <RefreshCw size={12} aria-hidden="true" />
                        <span>{t("Refresh")}</span>
                      </button>
                      <button
                        type="button"
                        className="wt-btn-soft"
                        disabled={busy}
                        onClick={() => {
                          setProjectId("");
                          setAdminKey("");
                          void saveHeliusAdminCredentials(core, "", "").then(
                            (r) => setHeliusUsage(r),
                          );
                        }}
                      >
                        <span>{t("Disconnect")}</span>
                      </button>
                    </div>
                  </div>
                ) : (
                  <div className="wt-form-stack">
                    <label className="wt-field">
                      <span>{t("Helius Project ID")}</span>
                      <input
                        value={projectId}
                        onChange={(e) => setProjectId(e.target.value)}
                        placeholder="prj_..."
                        spellCheck={false}
                      />
                    </label>
                    <label className="wt-field">
                      <span>{t("API Key")}</span>
                      <input
                        type="password"
                        value={adminKey}
                        onChange={(e) => setAdminKey(e.target.value)}
                        placeholder="••••••••"
                        autoComplete="off"
                      />
                    </label>
                    <button
                      type="button"
                      className="wt-btn-soft"
                      disabled={busy || !projectId.trim() || !adminKey.trim()}
                      onClick={() => void handleSaveHeliusAdmin()}
                    >
                      {t("Connect Helius Billing")}
                    </button>
                  </div>
                )}
              </div>
            </details>
          </>
        )}
      </div>
    </Dialog>
  );
}
