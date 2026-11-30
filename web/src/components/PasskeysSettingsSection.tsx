import { useEffect, useState, type FormEvent } from "react";
import { ExternalLink, KeyRound, Plus, Trash2 } from "../icons";
import {
  deleteOwnerPasskey,
  isWebAuthnAvailable,
  listOwnerPasskeys,
  registerOwnerPasskey,
  requestStepUpToken,
  type CoreRequestOnly,
  type OwnerPasskey,
} from "../wallets";
import { defaultPasskeyLabel, localhostPasskeyURL } from "./passkey-onboarding";

export function PasskeysSettingsSection({
  core,
  t,
}: {
  core: CoreRequestOnly;
  t: (key: string) => string;
}) {
  const [passkeys, setPasskeys] = useState<OwnerPasskey[]>([]);
  const [loading, setLoading] = useState(true);
  const [unavailable, setUnavailable] = useState(false);
  const [pendingAction, setPendingAction] = useState<
    null | { kind: "add" } | { kind: "delete"; passkey: OwnerPasskey }
  >(null);
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const webAuthnReady = isWebAuthnAvailable();
  const localhostUrl =
    typeof window !== "undefined" ? localhostPasskeyURL(window.location) : null;

  async function refresh() {
    setLoading(true);
    try {
      const res = await listOwnerPasskeys(core);
      setPasskeys(res.passkeys ?? []);
      setUnavailable(false);
    } catch {
      setUnavailable(true);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    void refresh();
  }, [core]);

  if (unavailable) return null;

  async function handleConfirm(event: FormEvent) {
    event.preventDefault();
    if (!pendingAction || !password || busy) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      if (pendingAction.kind === "add") {
        const beginStep = await requestStepUpToken(
          core,
          password,
          "passkey-register",
          "*",
        );
        const finishStep = await requestStepUpToken(
          core,
          password,
          "passkey-register",
          "*",
        );
        const res = await registerOwnerPasskey(
          core,
          defaultPasskeyLabel(),
          beginStep.stepUpToken,
          finishStep.stepUpToken,
        );
        setNotice(`${res.passkey.label}`);
      } else {
        const delStep = await requestStepUpToken(
          core,
          password,
          "passkey-delete",
          "*",
        );
        await deleteOwnerPasskey(
          core,
          pendingAction.passkey.credentialId,
          delStep.stepUpToken,
        );
        setNotice(t("Removed"));
      }
      setPassword("");
      setPendingAction(null);
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Passkey action failed"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      className="settings-modal-card"
      data-testid="settings-passkeys-section"
    >
      <div className="settings-modal-row">
        <div className="passkeys-title">
          <KeyRound size={14} aria-hidden="true" />
          <strong>{t("Passkeys")}</strong>
          <span className="pill">{loading ? "…" : passkeys.length}</span>
        </div>
        {webAuthnReady ? (
          <button
            type="button"
            className="secondary"
            disabled={busy}
            onClick={() => {
              setError("");
              setNotice("");
              setPassword("");
              setPendingAction({ kind: "add" });
            }}
          >
            <Plus size={13} aria-hidden="true" />
            <span>{t("Add Passkey")}</span>
          </button>
        ) : localhostUrl ? (
          <a className="button secondary" href={localhostUrl}>
            <span>{t("Open localhost")}</span>
            <ExternalLink size={13} aria-hidden="true" />
          </a>
        ) : null}
      </div>

      {passkeys.length > 0 && (
        <ul className="passkeys-list" aria-label={t("Passkeys")}>
          {passkeys.map((pk) => (
            <li key={pk.credentialId} className="passkey-row">
              <div className="passkey-meta">
                <span>{pk.label || t("Passkey")}</span>
                {pk.createdAt > 0 && (
                  <time className="passkey-date">
                    {new Date(pk.createdAt * 1000).toISOString().slice(0, 10)}
                  </time>
                )}
              </div>
              <button
                type="button"
                className="icon-button"
                aria-label={`${t("Remove")} ${pk.label || t("Passkey")}`}
                title={t("Remove")}
                disabled={busy}
                onClick={() => {
                  setError("");
                  setNotice("");
                  setPassword("");
                  setPendingAction({ kind: "delete", passkey: pk });
                }}
              >
                <Trash2 size={13} aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      )}

      {pendingAction && (
        <form className="settings-inline-form" onSubmit={handleConfirm}>
          <input
            type="password"
            aria-label={t("Owner password")}
            placeholder={t("Owner password")}
            autoFocus
            autoComplete="current-password"
            minLength={6}
            maxLength={1024}
            required
            disabled={busy}
            value={password}
            onChange={(e) => {
              setPassword(e.target.value);
              setError("");
            }}
          />
          <button
            type="submit"
            className="primary"
            disabled={busy || password.length < 6}
          >
            {busy
              ? t("Checking…")
              : pendingAction.kind === "add"
                ? t("Add Passkey")
                : t("Remove")}
          </button>
          <button
            type="button"
            className="secondary"
            disabled={busy}
            onClick={() => {
              setPendingAction(null);
              setPassword("");
              setError("");
            }}
          >
            {t("Cancel")}
          </button>
        </form>
      )}

      {error && (
        <p className="core-error" role="alert">
          {error}
        </p>
      )}
      {notice && !error && <p role="status">{notice}</p>}
    </div>
  );
}
