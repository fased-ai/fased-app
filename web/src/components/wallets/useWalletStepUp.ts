import { useRef, useState, type FormEvent } from "react";
import { CoreError } from "../../core";
import {
  isWebAuthnAvailable,
  registerOwnerPasskey,
  requestPasskeyStepUpToken,
  requestStepUpToken,
  setLocalOwnerPassword,
  type CoreRequestOnly,
  type SolanaWallet,
} from "../../wallets";
import { shortAddress } from "./wallet-helpers";
import type { StepUpMode } from "./StepUpModal";

export function isStepUpAuthError(err: unknown): boolean {
  return (
    err instanceof CoreError &&
    (err.code === "wrong_password" ||
      err.code === "step_up_required" ||
      err.code === "owner_password_required" ||
      err.code === "signer_owner_auth_unenrolled")
  );
}

export function useWalletStepUp({
  core,
  ownerPasswordSet,
  setOwnerPasswordSet,
  setBusy,
  setError,
  setNotice,
  loadWallets,
  t,
}: {
  core: CoreRequestOnly;
  ownerPasswordSet: boolean;
  setOwnerPasswordSet: (v: boolean) => void;
  setBusy: (v: boolean) => void;
  setError: (v: string) => void;
  setNotice: (v: string) => void;
  loadWallets: () => Promise<SolanaWallet[]>;
  t: (key: string) => string;
}) {
  const [stepUpMode, setStepUpMode] = useState<StepUpMode>("");
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpPasswordConfirm, setStepUpPasswordConfirm] = useState("");
  const [stepUpError, setStepUpError] = useState("");
  const [stepUpSummary, setStepUpSummary] = useState<
    { label: string; value: string; mono?: boolean }[]
  >([]);
  const pendingStepUpRef = useRef<{
    action: string;
    walletId: string;
    bindingDigest?: string;
    summary?: { label: string; value: string; mono?: boolean }[];
    fn: (stepUpToken?: string) => Promise<void>;
  } | null>(null);

  async function runWithStepUp(
    action: string,
    walletId: string,
    fn: (stepUpToken?: string) => Promise<void>,
    initialToken?: string,
    bindingDigest?: string,
    summary?: { label: string; value: string; mono?: boolean }[],
  ): Promise<boolean> {
    try {
      await fn(initialToken || undefined);
      return true;
    } catch (err) {
      if (
        !initialToken &&
        err instanceof CoreError &&
        (err.code === "owner_password_required" ||
          err.code === "step_up_required")
      ) {
        const effectiveDigest = err.bindingDigest || bindingDigest;
        const rows = [...(summary ?? [])];
        if (
          effectiveDigest &&
          !rows.some((r) => r.label === "Digest" || r.label === "Tx Digest")
        ) {
          rows.push({
            label: "Digest",
            value: shortAddress(effectiveDigest, 8, 8),
            mono: true,
          });
        }
        pendingStepUpRef.current = {
          action,
          walletId,
          bindingDigest: effectiveDigest,
          summary: rows,
          fn,
        };
        setStepUpPassword("");
        setStepUpPasswordConfirm("");
        setStepUpError("");
        setStepUpSummary(rows);
        setStepUpMode(
          err.code === "owner_password_required" ? "password_setup" : "step_up",
        );
        return false;
      }
      throw err;
    }
  }

  async function handleSubmitPasskeyStepUp() {
    const pending = pendingStepUpRef.current;
    if (!pending) return;
    setBusy(true);
    setError("");
    setStepUpError("");
    try {
      const res = await requestPasskeyStepUpToken(
        core,
        pending.action,
        pending.walletId,
        pending.bindingDigest ?? "",
      );
      await runWithStepUp(
        pending.action,
        pending.walletId,
        pending.fn,
        res.stepUpToken,
        pending.bindingDigest,
        pending.summary,
      );
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([]);
      setStepUpError("");
      setStepUpMode("");
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Passkey confirmation failed";
      if (isStepUpAuthError(err)) {
        setStepUpError(msg);
      } else {
        pendingStepUpRef.current = null;
        setStepUpMode("");
        setStepUpSummary([]);
        setStepUpError("");
        setError(msg);
      }
    } finally {
      setBusy(false);
    }
  }

  async function completePasskeyRegistration(password?: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      let beginTok: string | undefined;
      let finishTok: string | undefined;
      if (ownerPasswordSet && password) {
        beginTok = (
          await requestStepUpToken(core, password, "passkey-register", "*")
        ).stepUpToken;
        finishTok = (
          await requestStepUpToken(core, password, "passkey-register", "*")
        ).stepUpToken;
      }
      const res = await registerOwnerPasskey(
        core,
        `Passkey ${new Date().toISOString().slice(0, 10)}`,
        beginTok,
        finishTok,
      );
      setNotice(`Passkey added (${res.passkey.label})`);
      await loadWallets();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Passkey setup failed");
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setBusy(false);
    }
  }

  async function handleRegisterPasskey() {
    if (!isWebAuthnAvailable()) {
      setError("Passkeys require localhost or HTTPS");
      return;
    }
    if (ownerPasswordSet) {
      pendingStepUpRef.current = null;
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setStepUpSummary([{ label: t("Action"), value: t("Add Passkey") }]);
      setStepUpMode("passkey_register");
      return;
    }
    await completePasskeyRegistration();
  }

  async function handleSubmitStepUp(e: FormEvent) {
    e.preventDefault();
    const pw = stepUpPassword;
    const mode = stepUpMode;
    if (mode === "password_setup" && pw !== stepUpPasswordConfirm) {
      setStepUpError(t("Passwords do not match"));
      return;
    }
    if (mode === "passkey_register") {
      setStepUpPassword("");
      setStepUpError("");
      setStepUpMode("");
      setStepUpSummary([]);
      await completePasskeyRegistration(pw);
      return;
    }
    setBusy(true);
    setError("");
    setStepUpError("");
    let authStage = true;
    try {
      const pending = pendingStepUpRef.current;
      if (mode === "password_setup") {
        await setLocalOwnerPassword(core, pw);
        setOwnerPasswordSet(true);
      }
      let stepUpToken = "";
      if (pending) {
        const res = await requestStepUpToken(
          core,
          pw,
          pending.action,
          pending.walletId,
          pending.bindingDigest ?? "",
        );
        stepUpToken = res.stepUpToken;
      }
      authStage = false;
      if (pending) {
        await runWithStepUp(
          pending.action,
          pending.walletId,
          pending.fn,
          stepUpToken,
          pending.bindingDigest,
          pending.summary,
        );
      } else {
        setNotice("Owner password saved");
        await loadWallets();
      }
      pendingStepUpRef.current = null;
      setStepUpMode("");
      setStepUpSummary([]);
      setStepUpError("");
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Confirmation failed";
      if (authStage || isStepUpAuthError(err)) {
        setStepUpError(msg);
      } else {
        pendingStepUpRef.current = null;
        setStepUpMode("");
        setStepUpSummary([]);
        setStepUpError("");
        setError(msg);
      }
    } finally {
      setStepUpPassword("");
      setStepUpPasswordConfirm("");
      setBusy(false);
    }
  }

  function openPasswordSetup() {
    pendingStepUpRef.current = null;
    setStepUpPassword("");
    setStepUpPasswordConfirm("");
    setStepUpMode("password_setup");
  }

  function closeStepUpModal() {
    pendingStepUpRef.current = null;
    setStepUpPassword("");
    setStepUpPasswordConfirm("");
    setStepUpSummary([]);
    setStepUpError("");
    setStepUpMode("");
  }

  return {
    stepUpMode,
    stepUpPassword,
    setStepUpPassword,
    stepUpPasswordConfirm,
    setStepUpPasswordConfirm,
    stepUpError,
    setStepUpError,
    stepUpSummary,
    runWithStepUp,
    handleSubmitPasskeyStepUp,
    handleRegisterPasskey,
    handleSubmitStepUp,
    openPasswordSetup,
    closeStepUpModal,
  };
}
