import { ownerPasswordError } from "../connection";
import { ownerHandoff } from "../owner-handoff";
import { useUI } from "../ui-preferences";
import { InstanceSummary, RemoteConnection } from "./InstanceConnection";
import logo from "../assets/fased-logo.svg";
import logoLight from "../assets/fased-logo-light.svg";
import { captureOwnerSetup } from "../owner-setup";
import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import {
  ArrowRight,
  ExternalLink,
  KeyRound,
  ShieldCheck,
  Upload,
} from "../icons";
import { useCore } from "../core";
import { pendingMessage, unconfirmedMessage } from "../session-end";
import { SystemBackupRestoreModal } from "./SystemBackupRestoreModal";
import {
  isWebAuthnAvailable,
  listOwnerPasskeys,
  registerOwnerPasskey,
  requestStepUpToken,
} from "../auth-passkeys";
import {
  defaultPasskeyLabel,
  isPasskeyOnboardingDismissed,
  localhostPasskeyURL,
  markPasskeyOnboardingDismissed,
  shouldOfferPasskeyOnboarding,
} from "./passkey-onboarding";
// Module capture survives React StrictMode's repeated render/effect setup.
let ownerSetup = captureOwnerSetup(window.location.href, (url) =>
  history.replaceState(history.state, "", url),
);
let nativeProof: { instanceId: string; result: Promise<string> } | undefined;
let localProof: { code: string; result: Promise<void> } | undefined;
let pairProof: { code: string; result: Promise<void> } | undefined;
let localBrowserAttempt:
  { instance: string; result: Promise<void> } | undefined;
let nativeLocalAttempted = false;
let remoteAttempt: { instance: string; result: Promise<void> } | undefined;
function extractPairCode(raw: string): string {
  const trimmed = raw.trim();
  const match = trimmed.match(/#pair=([A-Za-z0-9_-]{43})(?:&|$)/);
  return match ? match[1] : trimmed;
}
function localPasswordDismissedKey(instanceId: string): string {
  return `fased.localPasswordOnboardingDismissed.${instanceId || "default"}`;
}
function isLocalPasswordOnboardingDismissed(instanceId: string): boolean {
  try {
    return localStorage.getItem(localPasswordDismissedKey(instanceId)) === "1";
  } catch {
    return false;
  }
}
function markLocalPasswordOnboardingDismissed(instanceId: string): void {
  try {
    localStorage.setItem(localPasswordDismissedKey(instanceId), "1");
  } catch {
    /* local storage unavailable */
  }
}
export function CoreGate({ children }: { children: ReactNode }) {
  const { t: uiText } = useUI();
  const core = useCore();
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [code, setCode] = useState(ownerSetup?.code ?? "");
  const [pairInput, setPairInput] = useState("");
  const [claimError, setClaimError] = useState("");
  const [passwordSignIn, setPasswordSignIn] = useState(false);
  const [pairGate, setPairGate] = useState(false);
  const [localPasswordDismissedId, setLocalPasswordDismissedId] = useState("");
  const [passkeyPrompt, setPasskeyPrompt] = useState<{
    password: string;
    instanceId: string;
    checking: boolean;
  } | null>(null);
  const [passkeyBusy, setPasskeyBusy] = useState(false);
  const [passkeyError, setPasskeyError] = useState("");
  const [restoreModalOpen, setRestoreModalOpen] = useState(false);
  const handoff = ownerHandoff(core.connection);
  const recoveryCommands = handoff?.recovery ?? [];
  const native = ["wails", "wails.localhost"].includes(
    window.location.hostname,
  );
  useEffect(
    () => () => {
      setPasskeyPrompt(null);
    },
    [],
  );
  useEffect(() => {
    if (!core.remoteAccess || !core.connection || ownerSetup?.mode === "pair")
      return;
    if (core.mode === "ready") {
      remoteAttempt = {
        instance: core.connection.instanceId,
        result: Promise.resolve(),
      };
      ownerSetup = null;
      setCode("");
      return;
    }
    if (!["locked", "unclaimed"].includes(core.mode)) return;
    try {
      if (
        !code &&
        (core.remoteSignedOut ||
          sessionStorage.getItem("fased.remote.signed-out") === "1")
      )
        return;
    } catch {
      if (!code && core.remoteSignedOut) return;
      /* OS-device authority still requires explicit Connect after this window's logout. */
    }
    if (!core.remoteEnrolled && !code) return;
    const instance = core.connection.instanceId;
    if (ownerSetup && ownerSetup.instanceId !== instance) {
      setCode("");
      setClaimError("Reopen Fased to connect.");
      return;
    }
    if (!remoteAttempt || remoteAttempt.instance !== instance) {
      remoteAttempt = {
        instance,
        result: core.authenticate("", code || undefined, false, true),
      };
    }
    let active = true;
    remoteAttempt.result
      .then(() => {
        ownerSetup = null;
        if (active) setCode("");
      })
      .catch(() => {
        if (active) setClaimError("Use an approved device or a setup link.");
      });
    return () => {
      active = false;
    };
  }, [
    core.remoteAccess,
    core.remoteEnrolled,
    core.remoteSignedOut,
    core.connection,
    core.mode,
    code,
  ]);
  useEffect(() => {
    if (core.mode === "ready") {
      localBrowserAttempt = undefined;
      return;
    }
    if (core.localSignedOut) {
      localBrowserAttempt = undefined;
      return;
    }
    let signedOut = false;
    try {
      signedOut = sessionStorage.getItem("fased.local.signed-out") === "1";
    } catch {}
    if (
      native ||
      !core.localAutoEnter ||
      !core.connection ||
      ownerSetup ||
      code ||
      signedOut ||
      !["locked", "unclaimed"].includes(core.mode)
    )
      return;
    const instance = core.connection.instanceId;
    if (!localBrowserAttempt || localBrowserAttempt.instance !== instance) {
      localBrowserAttempt = {
        instance,
        result: core.authenticate("", undefined, true),
      };
    }
    let active = true;
    localBrowserAttempt.result
      .then(() => {
        localBrowserAttempt = undefined;
      })
      .catch(() => {
        localBrowserAttempt = undefined;
        if (active)
          setClaimError(
            "Could not connect automatically. Click Open Fased to try again.",
          );
      });
    return () => {
      active = false;
    };
  }, [
    native,
    core.localAutoEnter,
    core.localSignedOut,
    core.connection,
    core.mode,
    code,
  ]);
  useEffect(() => {
    if (!native || !core.localAccess) return;
    if (core.mode === "ready") {
      nativeLocalAttempted = true;
      return;
    }
    if (!nativeLocalAttempted && ["locked", "unclaimed"].includes(core.mode)) {
      nativeLocalAttempted = true;
      void core
        .authenticate("", undefined, true)
        .catch(() => setClaimError("Reopen Fased to connect."));
    }
  }, [native, core.localAccess, core.mode]);
  useEffect(() => {
    if (ownerSetup?.mode === "local" && core.mode === "ready") {
      ownerSetup = null;
      setCode("");
      return;
    }
    if (
      ownerSetup?.mode !== "local" ||
      !core.connection ||
      !["locked", "unclaimed"].includes(core.mode)
    )
      return;
    if (ownerSetup.instanceId !== core.connection.instanceId) {
      ownerSetup = null;
      setCode("");
      setClaimError("Reopen Fased to connect.");
      return;
    }
    const proof = ownerSetup.code;
    if (!localProof || localProof.code !== proof) {
      localProof = { code: proof, result: core.authenticate("", proof, true) };
    }
    let active = true;
    localProof.result
      .then(() => {
        if (ownerSetup?.code === proof) ownerSetup = null;
        if (active) setCode("");
      })
      .catch(() => {
        if (ownerSetup?.code === proof) ownerSetup = null;
        if (active) {
          setCode("");
          setClaimError("Reopen Fased to connect.");
        }
      });
    return () => {
      active = false;
    };
  }, [core.mode, core.connection, code]);
  useEffect(() => {
    if (core.mode === "ready") {
      if (ownerSetup?.mode === "pair") {
        ownerSetup = null;
        setCode("");
      }
      setPasswordSignIn(false);
      setPairGate(false);
      return;
    }
    if (
      ownerSetup?.mode !== "pair" ||
      !core.connection ||
      !["locked", "unclaimed"].includes(core.mode)
    )
      return;
    if (ownerSetup.instanceId !== core.connection.instanceId) {
      ownerSetup = null;
      setCode("");
      setClaimError("Reopen Fased to connect.");
      return;
    }
    const proof = ownerSetup.code;
    if (!pairProof || pairProof.code !== proof) {
      pairProof = { code: proof, result: core.pair(proof) };
    }
    let active = true;
    pairProof.result
      .then(() => {
        if (ownerSetup?.code === proof) ownerSetup = null;
        if (active) {
          setCode("");
          setPairInput("");
        }
      })
      .catch(() => {
        if (ownerSetup?.code === proof) ownerSetup = null;
        if (active) {
          setCode("");
          setClaimError("Pairing link expired or already used.");
        }
      });
    return () => {
      active = false;
    };
  }, [core.mode, core.connection, code]);
  useEffect(() => {
    const receive = () => {
      const next = captureOwnerSetup(window.location.href, (url) =>
        history.replaceState(history.state, "", url),
      );
      if (!next) return;
      if (core.connection && next.instanceId !== core.connection.instanceId) {
        setClaimError("Reopen Fased to finish setup.");
        setCode("");
        return;
      }
      ownerSetup = next;
      setCode(next.code);
      setClaimError("");
    };
    window.addEventListener("hashchange", receive);
    return () => window.removeEventListener("hashchange", receive);
  }, [core.connection]);
  useEffect(() => {
    if (core.localAccess || core.mode !== "unclaimed" || !core.connection)
      return;
    const id = core.connection.instanceId;
    if (ownerSetup && ownerSetup.instanceId !== id) {
      ownerSetup = null;
      setCode("");
      return;
    }
    if (code || !native) return;
    if (!nativeProof || nativeProof.instanceId !== id) {
      nativeProof = {
        instanceId: id,
        result: (async () => {
          const response = await fetch("/api/v1/installation/claim-code", {
            cache: "no-store",
          });
          const result = await response.json();
          if (!response.ok || !/^[A-Za-z0-9_-]{43}$/.test(result.code ?? ""))
            throw Error("Reopen Fased to finish setup.");
          return result.code as string;
        })(),
      };
    }
    let active = true;
    nativeProof.result
      .then((value) => {
        if (active) setCode(value);
      })
      .catch(() => {
        if (active) setClaimError("Reopen Fased to finish setup.");
      });
    return () => {
      active = false;
    };
  }, [core.mode, core.connection, native, code, core.localAccess]);
  async function submitPair(event: FormEvent) {
    event.preventDefault();
    const cleaned = extractPairCode(pairInput);
    if (!cleaned) return;
    setClaimError("");
    try {
      await core.pair(cleaned);
      setPairInput("");
      setPairGate(false);
    } catch (e) {
      setClaimError(
        e instanceof Error
          ? e.message
          : "Invalid, expired, or already used pairing code.",
      );
    }
  }
  async function maybePromptPasskeyOnboarding(
    enteredPassword: string,
    instanceId: string,
  ) {
    try {
      const res = await listOwnerPasskeys(core);
      if (
        shouldOfferPasskeyOnboarding({
          webAuthnAvailable: isWebAuthnAvailable(),
          passkeyCount: res.count ?? res.passkeys?.length ?? 0,
          dismissed: isPasskeyOnboardingDismissed(instanceId),
        })
      ) {
        setPasskeyError("");
        setPasskeyPrompt({
          password: enteredPassword,
          instanceId,
          checking: false,
        });
        return;
      }
    } catch {
      /* signer unavailable or unsupported; enter workspace directly */
    }
    setPasskeyPrompt(null);
  }
  async function completePasskeyOnboarding() {
    if (!passkeyPrompt || passkeyBusy) return;
    setPasskeyBusy(true);
    setPasskeyError("");
    try {
      const beginStep = await requestStepUpToken(
        core,
        passkeyPrompt.password,
        "passkey-register",
        "*",
      );
      await registerOwnerPasskey(
        core,
        defaultPasskeyLabel(),
        beginStep.stepUpToken,
      );
      markPasskeyOnboardingDismissed(passkeyPrompt.instanceId);
      setPasskeyPrompt(null);
    } catch (err) {
      setPasskeyError(
        err instanceof Error ? err.message : "Passkey setup was cancelled.",
      );
    } finally {
      setPasskeyBusy(false);
    }
  }
  function skipPasskeyOnboarding() {
    if (passkeyPrompt) {
      markPasskeyOnboardingDismissed(passkeyPrompt.instanceId);
    }
    setPasskeyError("");
    setPasskeyPrompt(null);
  }
  async function submit(event: FormEvent) {
    event.preventDefault();
    const enteredPassword = password;
    const wasUnclaimed = core.mode === "unclaimed";
    if (wasUnclaimed) {
      const error = ownerPasswordError(enteredPassword, 8);
      if (error) return setClaimError(error);
    }
    const instanceId = core.connection?.instanceId ?? "";
    const shouldCheckPasskey =
      wasUnclaimed &&
      isWebAuthnAvailable() &&
      !isPasskeyOnboardingDismissed(instanceId);
    if (shouldCheckPasskey) {
      setPasskeyPrompt({
        password: enteredPassword,
        instanceId,
        checking: true,
      });
    }
    try {
      await core.authenticate(
        enteredPassword,
        wasUnclaimed ? code.trim() : undefined,
      );
      if (core.remoteAccess)
        await core.authenticate("", undefined, false, true, true);
      setPassword("");
      setCode("");
      ownerSetup = null;
      nativeProof = undefined;
      if (shouldCheckPasskey) {
        await maybePromptPasskeyOnboarding(enteredPassword, instanceId);
      }
    } catch {
      setPasskeyPrompt(null);
      /* error is rendered by the core controller */
    }
  }
  const activeInstanceId = core.connection?.instanceId ?? core.instanceId ?? "";
  const needsRemotePasswordOnboarding =
    core.mode === "ready" &&
    !passkeyPrompt &&
    core.pairingAvailable &&
    !core.localAccess &&
    !core.passwordAvailable;
  const needsLocalPasswordOnboarding =
    core.mode === "ready" &&
    !passkeyPrompt &&
    core.localAccess &&
    core.localAutoEnter &&
    !core.passwordAvailable &&
    !core.aiFixture &&
    localPasswordDismissedId !== (activeInstanceId || "__local__") &&
    !isLocalPasswordOnboardingDismissed(activeInstanceId);
  const needsFirstRunPassword =
    needsRemotePasswordOnboarding || needsLocalPasswordOnboarding;
  if (core.mode === "ready" && !passkeyPrompt && !needsFirstRunPassword) {
    return children;
  }
  const pairingInProgress =
    ownerSetup?.mode === "pair" && ["locked", "unclaimed"].includes(core.mode);
  const minimalLocalGate =
    core.localAccess &&
    (core.localAutoEnter || native) &&
    !passwordSignIn &&
    !code &&
    !core.passwordAvailable &&
    core.mode !== "error";
  const autoEnteringLocal =
    !native &&
    core.localAutoEnter &&
    !core.localSignedOut &&
    !claimError &&
    !ownerSetup &&
    !code &&
    ["locked", "unclaimed"].includes(core.mode);
  const showPairForm =
    core.pairingAvailable &&
    !passwordSignIn &&
    (!core.remoteAccess || !core.remoteEnrolled) &&
    (pairGate ||
      (core.mode === "unclaimed" &&
        !(ownerSetup && !ownerSetup.mode && code)) ||
      (core.mode === "locked" && !core.passwordAvailable));
  return (
    <main className="core-gate">
      <section className="core-auth panel">
        <div className="core-auth-brand">
          <img
            src={logo}
            alt=""
            width="28"
            height="28"
            className="brand-mark-dark"
          />
          <img
            src={logoLight}
            alt=""
            width="28"
            height="28"
            className="brand-mark-light"
          />
          <strong>Fased</strong>
        </div>
        {!minimalLocalGate && <InstanceSummary compact />}
        {core.error === unconfirmedMessage && (
          <p className="core-error" role="alert">
            {uiText(unconfirmedMessage)}
          </p>
        )}
        {needsFirstRunPassword ? (
          <form
            data-testid="first-run-password-step"
            onSubmit={(event: FormEvent) => {
              event.preventDefault();
              setClaimError("");
              const enteredPassword = password;
              const minLen = needsRemotePasswordOnboarding ? 8 : 6;
              const error = ownerPasswordError(enteredPassword, minLen);
              if (error) {
                setClaimError(error);
                return;
              }
              if (enteredPassword !== confirmPassword) {
                setClaimError("Passwords do not match.");
                return;
              }
              const targetInstance = activeInstanceId;
              const shouldCheckPasskey =
                isWebAuthnAvailable() &&
                !isPasskeyOnboardingDismissed(targetInstance);
              if (shouldCheckPasskey) {
                setPasskeyPrompt({
                  password: enteredPassword,
                  instanceId: targetInstance,
                  checking: true,
                });
              }
              void core
                .setOwnerPassword(enteredPassword)
                .then(async () => {
                  setPassword("");
                  setConfirmPassword("");
                  if (shouldCheckPasskey) {
                    await maybePromptPasskeyOnboarding(
                      enteredPassword,
                      targetInstance,
                    );
                  }
                })
                .catch((err) => {
                  setPasskeyPrompt(null);
                  setClaimError(
                    err instanceof Error
                      ? err.message
                      : "Failed to set owner password.",
                  );
                });
            }}
          >
            <div className="settings-body">
              {isWebAuthnAvailable() && (
                <span className="pill">{uiText("Step 1 of 2")}</span>
              )}
              <h1>{uiText("Create Owner Password")}</h1>
              <p className="field-note">
                {needsRemotePasswordOnboarding
                  ? uiText(
                      "Required once to protect server unlock and wallet custody.",
                    )
                  : uiText(
                      "Protects wallet custody and session unlock on this computer.",
                    )}
              </p>
              <label htmlFor="first-run-owner-password">
                {uiText("New owner password")}
              </label>
              <input
                id="first-run-owner-password"
                type="password"
                autoFocus
                autoComplete="new-password"
                required
                minLength={needsRemotePasswordOnboarding ? 8 : 6}
                maxLength={1024}
                placeholder={
                  needsRemotePasswordOnboarding
                    ? uiText("At least 8 characters")
                    : uiText("At least 6 characters")
                }
                value={password}
                onChange={(e) => {
                  setPassword(e.target.value);
                  setClaimError("");
                }}
              />
              <label htmlFor="first-run-owner-password-confirm">
                {uiText("Confirm Owner Password")}
              </label>
              <input
                id="first-run-owner-password-confirm"
                type="password"
                autoComplete="new-password"
                required
                minLength={needsRemotePasswordOnboarding ? 8 : 6}
                maxLength={1024}
                value={confirmPassword}
                onChange={(e) => {
                  setConfirmPassword(e.target.value);
                  setClaimError("");
                }}
              />
              {claimError && (
                <p className="core-error" role="alert">
                  {claimError}
                </p>
              )}
              <button className="primary" disabled={core.saving}>
                {core.saving
                  ? uiText("Saving…")
                  : uiText("Set password & continue")}
                <ArrowRight size={15} />
              </button>
              {needsLocalPasswordOnboarding && (
                <button
                  type="button"
                  className="secondary"
                  disabled={core.saving}
                  onClick={() => {
                    markLocalPasswordOnboardingDismissed(activeInstanceId);
                    setLocalPasswordDismissedId(
                      activeInstanceId || "__local__",
                    );
                    setPassword("");
                    setConfirmPassword("");
                    setClaimError("");
                  }}
                >
                  {uiText("Skip for now")}
                </button>
              )}
              <button
                type="button"
                className="secondary"
                data-testid="core-gate-restore-btn"
                disabled={core.saving}
                onClick={() => setRestoreModalOpen(true)}
              >
                <Upload size={14} aria-hidden="true" />
                <span>{uiText("Restore from backup")}</span>
              </button>
              {needsLocalPasswordOnboarding && (
                <details className="field-note">
                  <summary>{uiText("First session checklist")}</summary>
                  <ol>
                    <li>
                      {uiText("Set a password or skip this step to explore.")}
                    </li>
                    <li>
                      {uiText(
                        "Choose Paper in Portfolio to practice with simulated funds.",
                      )}
                    </li>
                    <li>
                      {uiText(
                        "Open Data & APIs to enable market feeds when you need charts.",
                      )}
                    </li>
                    <li>
                      {uiText(
                        "Add a wallet only when you’re ready. Paper works without one.",
                      )}
                    </li>
                  </ol>
                </details>
              )}
            </div>
          </form>
        ) : passkeyPrompt ? (
          passkeyPrompt.checking ? (
            <div className="empty-state" role="status">
              <ShieldCheck size={28} />
              <h1>{uiText("Opening your workspace")}</h1>
            </div>
          ) : (
            <div
              className="settings-body"
              data-testid="passkey-onboarding-step"
            >
              <span className="pill">{uiText("Step 2 of 2")}</span>
              <h1>{uiText("Add Passkey")}</h1>
              <p className="field-note">
                {uiText(
                  "Unlock Fased and approve wallet actions with Touch ID, Face ID, Windows Hello, or a security key.",
                )}
              </p>
              {passkeyError && (
                <p className="core-error" role="alert">
                  {passkeyError}
                </p>
              )}
              {isWebAuthnAvailable() ? (
                <button
                  type="button"
                  className="primary"
                  disabled={passkeyBusy}
                  onClick={() => void completePasskeyOnboarding()}
                >
                  <KeyRound size={15} aria-hidden="true" />
                  <span>
                    {passkeyBusy ? uiText("Checking…") : uiText("Add Passkey")}
                  </span>
                </button>
              ) : (
                localhostPasskeyURL(window.location) && (
                  <a
                    className="button secondary"
                    href={localhostPasskeyURL(window.location)!}
                  >
                    <span>{uiText("Open localhost")}</span>
                    <ExternalLink size={14} aria-hidden="true" />
                  </a>
                )
              )}
              <button
                type="button"
                className="secondary"
                disabled={passkeyBusy}
                onClick={skipPasskeyOnboarding}
              >
                {uiText("Skip")}
              </button>
            </div>
          )
        ) : core.mode === "loading" ? (
          <div className="empty-state" role="status">
            <ShieldCheck size={28} />
            <h1>{uiText("Opening your workspace")}</h1>
            <p>{uiText("Connecting to Fased…")}</p>
          </div>
        ) : core.mode === "error" ? (
          <div className="settings-body">
            <h1>
              {core.error === pendingMessage
                ? uiText("Workspace locked")
                : native
                  ? uiText("Connect to Fased")
                  : uiText("Connection unavailable")}
            </h1>
            {(!native || core.error === pendingMessage) && (
              <p className="core-error" role="alert">
                {core.error === pendingMessage
                  ? uiText(pendingMessage)
                  : core.error}
              </p>
            )}
            <button className="primary" onClick={() => void core.retry()}>
              {uiText("Retry connection")}
            </button>
          </div>
        ) : ownerSetup?.mode === "local" ||
          pairingInProgress ||
          autoEnteringLocal ? (
          <div className="empty-state" role="status">
            {uiText("Opening your workspace")}
          </div>
        ) : core.localAccess && !passwordSignIn && !code ? (
          !native &&
          !core.localAutoEnter &&
          !core.passwordAvailable &&
          core.localPasswordRequired ? (
            <form
              onSubmit={(event: FormEvent) => {
                event.preventDefault();
                setClaimError("");
                const enteredPassword = password;
                const creatingPassword = !core.signerPasswordConfigured;
                if (creatingPassword) {
                  const error = ownerPasswordError(enteredPassword, 6);
                  if (error) return setClaimError(error);
                }
                if (creatingPassword && enteredPassword !== confirmPassword) {
                  setClaimError("Passwords do not match.");
                  return;
                }
                const instanceId = core.connection?.instanceId ?? "";
                const shouldCheckPasskey =
                  creatingPassword &&
                  isWebAuthnAvailable() &&
                  !isPasskeyOnboardingDismissed(instanceId);
                if (shouldCheckPasskey) {
                  setPasskeyPrompt({
                    password: enteredPassword,
                    instanceId,
                    checking: true,
                  });
                }
                void core
                  .unlockLocalWalletPassword(enteredPassword)
                  .then(async () => {
                    setPassword("");
                    setConfirmPassword("");
                    if (shouldCheckPasskey) {
                      await maybePromptPasskeyOnboarding(
                        enteredPassword,
                        instanceId,
                      );
                    }
                  })
                  .catch((err) => {
                    setPasskeyPrompt(null);
                    setClaimError(
                      err instanceof Error
                        ? err.message
                        : "Incorrect owner password.",
                    );
                  });
              }}
            >
              <div className="settings-body">
                <h1>
                  {core.signerPasswordConfigured
                    ? uiText("Sign in")
                    : uiText("Set owner password")}
                </h1>
                <label htmlFor="local-owner-password">
                  {uiText("Owner password")}
                </label>
                <input
                  id="local-owner-password"
                  type="password"
                  autoFocus
                  autoComplete={
                    core.signerPasswordConfigured
                      ? "current-password"
                      : "new-password"
                  }
                  required
                  minLength={6}
                  maxLength={1024}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value);
                    setClaimError("");
                  }}
                />
                {!core.signerPasswordConfigured && (
                  <>
                    <label htmlFor="local-owner-password-confirm">
                      {uiText("Confirm Owner Password")}
                    </label>
                    <input
                      id="local-owner-password-confirm"
                      type="password"
                      autoComplete="new-password"
                      required
                      minLength={6}
                      maxLength={1024}
                      value={confirmPassword}
                      onChange={(e) => {
                        setConfirmPassword(e.target.value);
                        setClaimError("");
                      }}
                    />
                  </>
                )}
                {(claimError ||
                  (core.error && core.error !== unconfirmedMessage)) && (
                  <p className="core-error" role="alert">
                    {claimError || core.error}
                  </p>
                )}
                <button className="primary" disabled={core.saving}>
                  {core.saving
                    ? uiText("Checking…")
                    : core.signerPasswordConfigured
                      ? uiText("Sign in")
                      : uiText("Set password & sign in")}
                  <ArrowRight size={15} />
                </button>
              </div>
            </form>
          ) : (
            <div className="settings-body">
              <h1>{uiText("Open Fased")}</h1>
              {(native || core.localAutoEnter) && (
                <button
                  className="primary"
                  disabled={core.saving}
                  onClick={() => {
                    localBrowserAttempt = undefined;
                    setClaimError("");
                    void core
                      .authenticate("", undefined, true)
                      .catch(() =>
                        setClaimError(
                          native
                            ? "Reopen Fased to connect."
                            : "Could not connect automatically. Click Open Fased to try again.",
                        ),
                      );
                  }}
                >
                  {uiText("Open Fased")}
                </button>
              )}
              {(claimError || !(native || core.localAutoEnter)) && (
                <p
                  className={claimError ? "core-error" : undefined}
                  role={claimError ? "alert" : "status"}
                >
                  {uiText(claimError || "Open Fased on this computer.")}
                </p>
              )}
              {core.passwordAvailable && (
                <button
                  type="button"
                  className="secondary"
                  onClick={() => setPasswordSignIn(true)}
                >
                  {uiText("Use password")}
                </button>
              )}
            </div>
          )
        ) : core.remoteAccess &&
          !passwordSignIn &&
          (core.remoteEnrolled ||
            (Boolean(code) && ownerSetup?.mode !== "pair")) ? (
          <div className="settings-body">
            <h1>{uiText("Open Fased")}</h1>
            {core.mode === "unclaimed" || core.remoteEnrolled || code ? (
              <button
                type="button"
                className="primary"
                disabled={core.saving}
                onClick={() => {
                  const instance = core.connection?.instanceId ?? "";
                  const attempt = core.authenticate(
                    "",
                    code || undefined,
                    false,
                    true,
                    true,
                  );
                  remoteAttempt = instance
                    ? { instance, result: attempt }
                    : undefined;
                  void attempt.catch(() =>
                    setClaimError("Use an approved device or a setup link."),
                  );
                }}
              >
                {uiText("Connect")}
              </button>
            ) : (
              <p role={claimError ? "alert" : "status"}>
                {uiText(
                  claimError || "Use an approved device or a setup link.",
                )}
              </p>
            )}
            {(core.mode === "unclaimed" || core.remoteEnrolled || code) &&
              claimError && (
                <p className="core-error" role="alert">
                  {uiText(claimError)}
                </p>
              )}
            {core.passwordAvailable && core.mode === "locked" && (
              <button
                type="button"
                className="secondary"
                onClick={() => setPasswordSignIn(true)}
              >
                {uiText("Use password")}
              </button>
            )}
          </div>
        ) : showPairForm ? (
          <form onSubmit={submitPair}>
            <div className="settings-body">
              <h1>{uiText("Pair this device")}</h1>
              <p className="field-note">
                {uiText(
                  "Open the 1-click setup link from your server terminal, or paste the pairing code below.",
                )}
              </p>
              <label htmlFor="pair-code">{uiText("Pairing code")}</label>
              <input
                id="pair-code"
                type="text"
                autoFocus
                autoComplete="off"
                spellCheck={false}
                required
                value={pairInput}
                onChange={(e) => {
                  setPairInput(e.target.value);
                  setClaimError("");
                }}
              />
              {claimError && (
                <p className="core-error" role="alert">
                  {uiText(claimError)}
                </p>
              )}
              <button
                className="primary"
                disabled={core.saving || !pairInput.trim()}
              >
                {core.saving ? uiText("Checking…") : uiText("Pair")}
                <ArrowRight size={15} />
              </button>
              <pre>
                <code>fased-app pair</code>
              </pre>
              {core.passwordAvailable && core.mode === "locked" && (
                <button
                  type="button"
                  className="secondary"
                  onClick={() => {
                    setClaimError("");
                    setPairGate(false);
                    setPasswordSignIn(true);
                  }}
                >
                  {uiText("Use password")}
                </button>
              )}
            </div>
          </form>
        ) : (
          <form onSubmit={submit}>
            <div className="settings-body">
              <h1>
                {core.mode === "unclaimed"
                  ? uiText("Claim this workspace")
                  : uiText("Sign in")}
              </h1>
              {core.mode === "unclaimed" && !code && (
                <p role="status">
                  {uiText(
                    claimError || "Open the setup link from your installation.",
                  )}
                </p>
              )}
              <label htmlFor="owner-password">
                {core.mode === "unclaimed"
                  ? uiText("Create owner password")
                  : uiText("Owner password")}
              </label>
              <input
                id="owner-password"
                type="password"
                autoFocus={core.mode === "locked"}
                autoComplete={
                  core.mode === "unclaimed"
                    ? "new-password"
                    : "current-password"
                }
                required
                minLength={core.mode === "unclaimed" ? 8 : undefined}
                maxLength={1024}
                placeholder={
                  core.mode === "unclaimed"
                    ? uiText("At least 8 characters")
                    : undefined
                }
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
              {core.error && core.error !== unconfirmedMessage && (
                <p className="core-error" role="alert">
                  {core.error ||
                    (core.mode === "unclaimed"
                      ? uiText("Reopen Fased to finish setup.")
                      : "")}
                </p>
              )}
              <button
                className="primary"
                disabled={core.saving || (core.mode === "unclaimed" && !code)}
              >
                {core.saving
                  ? uiText("Checking…")
                  : core.mode === "unclaimed"
                    ? uiText("Claim workspace")
                    : uiText("Sign in")}
                <ArrowRight size={15} />
              </button>
              {core.mode === "unclaimed" &&
                (Boolean(code) || core.localAccess) && (
                  <button
                    type="button"
                    className="secondary"
                    data-testid="core-gate-restore-btn"
                    disabled={core.saving}
                    onClick={() => setRestoreModalOpen(true)}
                  >
                    <Upload size={14} aria-hidden="true" />
                    <span>{uiText("Restore from backup")}</span>
                  </button>
                )}
              {core.mode === "locked" &&
                core.passkeyLoginAvailable &&
                isWebAuthnAvailable() && (
                  <button
                    type="button"
                    className="secondary"
                    disabled={core.saving}
                    data-testid="passkey-unlock-btn"
                    onClick={() => void core.loginWithPasskey().catch(() => {})}
                  >
                    <KeyRound size={15} aria-hidden="true" />
                    <span>{uiText("Unlock with Passkey")}</span>
                  </button>
                )}
              {core.mode === "locked" &&
                core.pairingAvailable &&
                (!core.remoteAccess || !core.remoteEnrolled) && (
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => {
                      setClaimError("");
                      setPasswordSignIn(false);
                      setPairGate(true);
                    }}
                  >
                    {uiText("Use pairing code")}
                  </button>
                )}
              {core.mode === "locked" && (
                <details>
                  <summary>{uiText("Recovery")}</summary>
                  <>
                    <p>{uiText("Run on this instance")}</p>
                    <pre
                      style={{
                        whiteSpace: "pre-wrap",
                        overflowWrap: "anywhere",
                      }}
                    >
                      <code>
                        {handoff
                          ? recoveryCommands.join("\n")
                          : core.connection?.location === "remote"
                            ? "sudo systemctl stop fased-app fased-signer\nsudo fased-app recover --data-dir /var/lib/fased-app\nsudo systemctl start fased-signer fased-app"
                            : "fased-app recover"}
                      </code>
                    </pre>
                  </>
                </details>
              )}
            </div>
          </form>
        )}
        {native &&
          core.connection?.location !== "remote" &&
          core.mode !== "loading" &&
          !minimalLocalGate &&
          !autoEnteringLocal &&
          !needsFirstRunPassword &&
          !passkeyPrompt && (
            <RemoteConnection expanded={core.mode === "error"} />
          )}
        {restoreModalOpen && (
          <SystemBackupRestoreModal
            mode="restore"
            claimCode={code || undefined}
            onClose={() => setRestoreModalOpen(false)}
          />
        )}
      </section>
    </main>
  );
}
