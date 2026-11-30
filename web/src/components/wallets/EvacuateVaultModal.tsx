import { useState, type FormEvent } from "react";
import { Shield } from "../../icons";
import { Dialog } from "../shared";
import { type PanicEvacuateResponse, type SolanaWallet } from "../../wallets";
import { shortAddress } from "./wallet-helpers";

export function EvacuateVaultModal({
  wallets,
  busy,
  t,
  onRunPanic,
  onClose,
}: {
  wallets: SolanaWallet[];
  busy: boolean;
  t: (key: string) => string;
  onRunPanic: (req: {
    destinationVault: string;
    dryRun: boolean;
    reason?: string;
  }) => Promise<PanicEvacuateResponse | null>;
  onClose: () => void;
}) {
  const vaultWallets = wallets.filter(
    (w) => w.role === "vault" || w.custody === "hardware_standard",
  );
  const [destinationVault, setDestinationVault] = useState(
    vaultWallets[0] ? `@wallet:${vaultWallets[0].id}` : "",
  );
  const [reason, setReason] = useState("");
  const [result, setResult] = useState<PanicEvacuateResponse | null>(null);
  const [error, setError] = useState("");

  async function handlePreview(e: FormEvent) {
    e.preventDefault();
    setError("");
    try {
      const res = await onRunPanic({
        destinationVault: destinationVault.trim(),
        dryRun: true,
        reason: reason.trim() || "Emergency evacuation preview",
      });
      if (res) setResult(res);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not preview evacuation",
      );
    }
  }

  async function handleExecute() {
    setError("");
    try {
      const res = await onRunPanic({
        destinationVault: destinationVault.trim(),
        dryRun: false,
        reason: reason.trim() || "Emergency Evacuate to Vault",
      });
      if (res) setResult(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Evacuation failed");
    }
  }

  return (
    <Dialog title={t("Evacuate to Vault")} onClose={onClose} wide>
      <div className="wt-wmodal-stack">
        {error && <div className="wt-notice-err">{error}</div>}
        <form className="wt-wform" onSubmit={(e) => void handlePreview(e)}>
          <label className="wt-field">
            <span>{t("Destination vault")}</span>
            <input
              value={destinationVault}
              onChange={(e) => {
                setDestinationVault(e.target.value);
                setResult(null);
              }}
              placeholder={t("Choose Vault wallet or paste Solana address")}
              required
            />
          </label>
          {vaultWallets.length > 0 && (
            <div className="wt-preset-chips">
              {vaultWallets.map((v) => (
                <button
                  key={v.id}
                  type="button"
                  aria-pressed={destinationVault === `@wallet:${v.id}`}
                  onClick={() => {
                    setDestinationVault(`@wallet:${v.id}`);
                    setResult(null);
                  }}
                >
                  {v.name}
                </button>
              ))}
            </div>
          )}
          <label className="wt-field">
            <span>{t("Reason")}</span>
            <input
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t("Optional audit note")}
            />
          </label>
          <button type="submit" className="wt-btn-soft" disabled={busy}>
            <Shield size={14} aria-hidden="true" />
            <span>{t("Preview evacuation")}</span>
          </button>
        </form>

        {result && (
          <div className="wt-review-box">
            <div className="wt-review-kv">
              <span>{t("Destination")}</span>
              <span className="f-mono">
                {shortAddress(result.destinationAddress, 8, 8)}
              </span>
            </div>
            <div className="wt-review-kv">
              <span>{t("Active triggers to pause")}</span>
              <strong className="f-mono">{result.pausedTriggers}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Exchange accounts to freeze")}</span>
              <strong className="f-mono">{result.frozenVenues}</strong>
            </div>
            <div className="wt-review-kv">
              <span>{t("Hot wallets")}</span>
              <strong className="f-mono">{result.wallets.length}</strong>
            </div>
            {result.wallets.length > 0 && (
              <div className="wt-wtable-wrap">
                <table className="wt-wtable">
                  <thead>
                    <tr>
                      <th>{t("Wallet")}</th>
                      <th>{t("Sweep")}</th>
                      <th>{t("Status")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {result.wallets.map((w) => (
                      <tr key={w.walletId}>
                        <td>{w.walletName}</td>
                        <td className="f-mono">{`${w.sweepSol} SOL`}</td>
                        <td>
                          <span
                            className={`f-pill${w.status === "executed" ? " is-ok" : w.status === "failed" ? " is-danger" : ""}`}
                          >
                            {w.status}
                          </span>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            {result.dryRun ? (
              <button
                type="button"
                className="wt-btn-rose"
                disabled={busy}
                onClick={() => void handleExecute()}
              >
                {t("Freeze all & evacuate now")}
              </button>
            ) : (
              <div className="wt-notice-ok">
                {t("Global kill switch active — evacuation complete")}
              </div>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
