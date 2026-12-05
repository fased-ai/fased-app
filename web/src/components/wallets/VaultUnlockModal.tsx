import { useState, type FormEvent } from "react";
import { LockKeyhole } from "../../icons";
import {
  isWebAuthnAvailable,
  requestPasskeyStepUpToken,
  unlockSignerVault,
  type CoreRequestOnly,
  type VaultLockStatus,
} from "../../wallets";
import { Dialog } from "../shared";

export function VaultUnlockModal({
  core,
  status = null,
  passkeyEnabled = false,
  t,
  onClose,
  onUnlocked,
}: {
  core: CoreRequestOnly;
  status?: VaultLockStatus | null;
  passkeyEnabled?: boolean;
  t: (key: string) => string;
  onClose: () => void;
  onUnlocked: () => Promise<void> | void;
}) {
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  function handleClose() {
    setPassword("");
    setError("");
    onClose();
  }

  async function handlePasswordUnlock(e: FormEvent) {
    e.preventDefault();
    if (!password.trim()) {
      setError(t("Owner password is required."));
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      await unlockSignerVault(core, password);
      setPassword("");
      await onUnlocked();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Failed to unlock signer vault"),
      );
    } finally {
      setSubmitting(false);
    }
  }

  async function handlePasskeyUnlock() {
    setSubmitting(true);
    setError("");
    try {
      const { stepUpToken } = await requestPasskeyStepUpToken(
        core,
        "vault-unlock",
        "*",
      );
      await unlockSignerVault(core, "", stepUpToken);
      setPassword("");
      await onUnlocked();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Passkey unlock failed"));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog title={t("Signer Vault Locked")} onClose={handleClose}>
      <form
        className="wt-form-stack"
        onSubmit={(e) => void handlePasswordUnlock(e)}
      >
        <div className="wt-review-box">
          <div className="wt-review-kv">
            <span>{t("Status")}</span>
            <strong>
              <LockKeyhole size={13} aria-hidden="true" /> {t("Locked")}
            </strong>
          </div>
          {status?.lockedReason && (
            <div className="wt-review-kv">
              <span>{t("Reason")}</span>
              <span>{status.lockedReason}</span>
            </div>
          )}
        </div>

        {error && (
          <div className="wt-notice-err" role="alert">
            {error}
          </div>
        )}

        <label className="wt-field">
          <span>{t("Owner password")}</span>
          <input
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => {
              setPassword(e.target.value);
              if (error) setError("");
            }}
            placeholder={t("Enter owner password to unlock")}
            autoFocus
          />
        </label>

        <div className="wt-rail-btns">
          <button
            type="button"
            className="wt-btn-soft"
            disabled={submitting}
            onClick={handleClose}
          >
            {t("Cancel")}
          </button>
          {passkeyEnabled && isWebAuthnAvailable() && (
            <button
              type="button"
              className="wt-btn-soft"
              disabled={submitting}
              onClick={() => void handlePasskeyUnlock()}
            >
              {t("Unlock with Passkey")}
            </button>
          )}
          <button
            type="submit"
            className="wt-btn-rose-sm"
            disabled={submitting}
          >
            {submitting ? t("Unlocking…") : t("Unlock Vault")}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
