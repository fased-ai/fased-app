import { useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { CoreError, useCore } from "../core";
import {
  Check,
  Copy,
  Download,
  KeyRound,
  LockKeyhole,
  RotateCcw,
  ShieldCheck,
  Upload,
} from "../icons";
import {
  downloadSystemBackup,
  selectNativeArchive,
  type BackupInput,
  validNewBackupPassphrase,
  formatSystemBytes,
  restoreSystemBackupFile,
  verifySystemBackupFile,
  type RecoveryKeyResponse,
  type SystemBackupStatus,
  type SystemBackupVerifyResult,
} from "../system-admin";
import { useUI } from "../ui-preferences";
import { useWorkspace } from "../workspace";
import { Dialog } from "./shared";
import { StepUpModal } from "./wallets/StepUpModal";
import { useWalletStepUp } from "./wallets/useWalletStepUp";

const executorWarning =
  "Keep the old executor offline. Restored automation stays paused. Check open orders and pending work before reactivating automation.";
const signerWarning =
  "The restored signer is frozen and live mainnet trading is disabled.";
const rootWarning =
  "This backup retains an HD root that can recreate vault keys. Treat it as a full secret backup.";
const reexportWarning =
  "Keep this archive. Until the missing keys are recovered, you cannot create another wallet backup.";
const standaloneWarning =
  "Vault private key records were excluded. Keep separate recovery material for wallets outside the retained HD root.";
const excludedWarning =
  "Cold Vault private keys were excluded from this backup; restore them from offline seed phrases if needed.";
const noCustodyWarning =
  "This backup does not include the custody wallet vault.";

// Only accept a coherent Core inventory before showing a verified summary.
// Both exclusion flags use omitempty. A missing flag never proves exclusion.
export function validBackupReview(result: SystemBackupVerifyResult) {
  const {
    custodyMeta: meta,
    custodyIncluded,
    vaultKeysExcluded,
    warnings = [],
    files,
  } = result;
  const count = (n: number) => Number.isSafeInteger(n) && n >= 0;
  if (
    result.valid !== true ||
    result.format !== "fased-backup/2" ||
    result.mode !== "full" ||
    typeof result.version !== "string" ||
    !result.version.trim() ||
    !count(result.createdAt) ||
    typeof result.hasAiVault !== "boolean" ||
    typeof custodyIncluded !== "boolean" ||
    !count(result.appDekCount) ||
    !count(result.databaseCount) ||
    result.databaseCount < (custodyIncluded ? 2 : 1) ||
    result.databaseCount > result.fileCount ||
    !Array.isArray(files) ||
    files.length !== result.fileCount ||
    new Set(files).size !== files.length ||
    !files.every((f) => typeof f === "string" && f.length > 0) ||
    !files.includes("core.sqlite") ||
    files.includes("signer-vault/custody.sqlite") !== custodyIncluded ||
    !Array.isArray(warnings) ||
    !warnings.every((w) => typeof w === "string" && w.trim()) ||
    (vaultKeysExcluded !== undefined && typeof vaultKeysExcluded !== "boolean")
  )
    return false;
  if (warnings.includes(standaloneWarning) && !warnings.includes(rootWarning))
    return false;
  if (!custodyIncluded)
    return (
      meta === undefined &&
      !vaultKeysExcluded &&
      !warnings.includes(rootWarning) &&
      !warnings.includes(excludedWarning)
    );
  if (
    !meta ||
    ![
      meta.hdRoots,
      meta.vaultWallets,
      meta.solanaWallets,
      meta.evmWallets,
      meta.hyperliquidKeys,
    ].every(count) ||
    (meta.lighterKeys !== undefined && !count(meta.lighterKeys)) ||
    (warnings.includes(rootWarning) &&
      (!meta.hdRoots || !meta.solanaWallets || !meta.vaultWallets)) ||
    meta.vaultWallets > meta.solanaWallets + meta.evmWallets ||
    (meta.vaultKeysExcluded !== undefined &&
      typeof meta.vaultKeysExcluded !== "boolean") ||
    Boolean(meta.vaultKeysExcluded) !== Boolean(vaultKeysExcluded) ||
    warnings.includes(noCustodyWarning)
  )
    return false;
  return vaultKeysExcluded
    ? warnings.includes(excludedWarning) && !warnings.includes(rootWarning)
    : !warnings.includes(excludedWarning);
}

// Derive the disclosure without replacing the receipt bound to the verified file.
export function backupDisclosure(review: SystemBackupVerifyResult) {
  const warnings = new Set(review.warnings);
  if (!review.custodyIncluded) {
    warnings.delete(signerWarning);
    warnings.add(executorWarning);
    return {
      label: null,
      warnings: [
        noCustodyWarning,
        ...[...warnings].filter((w) => w.trim() !== noCustodyWarning),
      ],
    };
  }
  // Older Core versions disclosed the retained root alone.
  if (warnings.has(rootWarning)) {
    warnings.add(standaloneWarning);
    warnings.add(reexportWarning);
  }
  warnings.add(executorWarning);
  warnings.add(signerWarning);
  return {
    label: review.vaultKeysExcluded
      ? "Excluded"
      : warnings.has(rootWarning)
        ? "Some keys excluded"
        : "Not excluded",
    warnings: [...warnings],
  };
}

type BackupModalProps = {
  mode: "backup" | "restore";
  status?: SystemBackupStatus | null;
  claimCode?: string;
  onClose: () => void;
  onCompleted?: (message: string) => void;
};

export function SystemBackupRestoreModal(props: BackupModalProps) {
  const core = useCore();
  const { state, tradeSelection } = useWorkspace();
  // A shared transport can outlive a login. Replace browser-held files,
  // secrets and owner challenges together when the review context changes.
  const scope = JSON.stringify([
    core.instanceId,
    core.mode,
    core.request.sessionEpoch(),
    props.mode,
    state.selectedProfile,
    tradeSelection.selectedAccountId,
    tradeSelection.activeHlVault,
  ]);
  return <BackupSession key={scope} core={core} {...props} />;
}

function BackupSession({
  core,
  mode,
  status,
  claimCode,
  onClose,
  onCompleted,
}: BackupModalProps & { core: ReturnType<typeof useCore> }) {
  const { t } = useUI();
  const backup = useRef<AbortController | null>(null);

  // Backup state
  const [passphrase, setPassphrase] = useState("");
  const [confirmPassphrase, setConfirmPassphrase] = useState("");
  const [recoveryKey, setRecoveryKey] = useState<RecoveryKeyResponse | null>(
    null,
  );
  const [recoverySaved, setRecoverySaved] = useState(false);
  const [copied, setCopied] = useState(false);
  const [includeCustody, setIncludeCustody] = useState(
    status ? status.custodyAvailable : true,
  );
  const [excludeVaultKeys, setExcludeVaultKeys] = useState(false);
  const [includeMarketData, setIncludeMarketData] = useState(false);

  // Restore state
  const [file, setFile] = useState<BackupInput | null>(null);
  const [restorePass, setRestorePass] = useState("");
  const [verified, setVerified] = useState<SystemBackupVerifyResult | null>(
    null,
  );

  // Shared state
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const stepUp = useWalletStepUp({
    core,
    ownerPasswordSet: core.passwordAvailable,
    setBusy,
    setError,
    t,
  });

  async function handleGenerateRecoveryKey() {
    setBusy(true);
    setError("");
    try {
      const res = await core.request<RecoveryKeyResponse>(
        "system/backup/recovery-key",
        "POST",
      );
      setRecoveryKey(res);
      setRecoverySaved(false);
      setPassphrase("");
      setConfirmPassphrase("");
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not generate key."),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleCopyRecoveryKey() {
    if (!recoveryKey) return;
    try {
      await navigator.clipboard.writeText(recoveryKey.recoveryKey);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setError(t("Copy failed."));
    }
  }

  async function handleSubmitBackup(event: FormEvent) {
    event.preventDefault();
    if (busy || stepUp.stepUpMode) return;
    setError("");
    const effectivePass = recoveryKey ? recoveryKey.recoveryKey : passphrase;
    if (!validNewBackupPassphrase(effectivePass)) {
      setError(t("Passphrase must be at least 12 characters."));
      return;
    }
    if (!recoveryKey && passphrase !== confirmPassphrase) {
      setError(t("Passphrases do not match."));
      return;
    }
    if (recoveryKey && !recoverySaved) {
      setError(t("Confirm you saved the recovery key offline."));
      return;
    }

    const controller = new AbortController();
    backup.current?.abort();
    backup.current = controller;
    setBusy(true);
    try {
      const ok = await stepUp.runWithStepUp(
        "system-backup",
        "*",
        async (stepUpToken) => {
          const result = await downloadSystemBackup(
            core,
            {
              mode: "full",
              stepUpToken,
              passphrase: effectivePass,
              includeCustody,
              excludeVaultKeys: includeCustody && excludeVaultKeys,
              includeMarketData,
            },
            controller.signal,
          );
          if (controller.signal.aborted) return;
          setPassphrase("");
          setConfirmPassphrase("");
          setRecoveryKey(null);
          onCompleted?.(
            `${result.filename} (${formatSystemBytes(result.bytes)})`,
          );
          onClose();
        },
        undefined,
        undefined,
        [
          {
            label: t("Mode"),
            value: includeCustody
              ? t("Encrypted full backup")
              : t("Encrypted app backup"),
          },
        ],
      );
      if (!ok) return;
    } catch (err) {
      setError(t(err instanceof Error ? err.message : "State backup failed."));
    } finally {
      setBusy(false);
    }
  }

  // One review owns the verify upload and any subsequent owner challenge.
  // Revocation does not cancel a restore already submitted to Core.
  const nativeInput = useRef<HTMLButtonElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const summary = useRef<HTMLDivElement>(null);
  const restoreError = useRef<HTMLParagraphElement>(null);
  const review = useRef<AbortController | null>(null);
  const applying = useRef(false);
  function discardReview() {
    review.current?.abort();
    review.current = null;
    setVerified(null);
  }
  useLayoutEffect(() => {
    setVerified(null);
    return () => {
      backup.current?.abort();
      review.current?.abort();
      review.current = null;
    };
  }, [claimCode]);
  const restoreLocked = busy || Boolean(stepUp.stepUpMode);

  // Verification removes its submit button. Land on the review, never Apply.
  useLayoutEffect(() => {
    if (mode !== "restore" || restoreLocked) return;
    if (error) restoreError.current?.focus();
    else if (verified) summary.current?.focus();
  }, [mode, verified, error, restoreLocked]);

  async function handleVerifyRestore(event: FormEvent) {
    event.preventDefault();
    if (restoreLocked || review.current || verified) return;
    setError("");
    if (!file) {
      setError(t("Select a .fasedbackup file."));
      return;
    }
    if (!restorePass) {
      setError(t("Enter backup passphrase or 24-word recovery key."));
      return;
    }
    setBusy(true);
    const controller = new AbortController();
    review.current = controller;
    try {
      const result = await verifySystemBackupFile(
        core,
        file,
        restorePass,
        claimCode,
        controller.signal,
      );
      if (!validBackupReview(result))
        throw new Error("Backup verification failed.");
      if (!controller.signal.aborted) setVerified(result);
    } catch (err) {
      if (controller.signal.aborted) return;
      discardReview();
      setError(
        t(err instanceof Error ? err.message : "Backup verification failed."),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleApplyRestore() {
    const signal = review.current?.signal;
    if (restoreLocked || !file || !verified || !signal || applying.current)
      return;
    setError("");
    setBusy(true);
    try {
      const doRestore = async (stepUpToken?: string) => {
        if (signal.aborted || applying.current) return;
        applying.current = true;
        try {
          await restoreSystemBackupFile(core, file, restorePass, {
            verified,
            stepUpToken,
            claimCode,
          });
        } catch (err) {
          if (signal.aborted) return;
          if (
            err instanceof CoreError &&
            (err.code === "step_up_required" ||
              err.code === "owner_password_required")
          )
            throw err;
          discardReview();
          if (err instanceof CoreError && err.code === "archive_mismatch")
            throw new Error(t("Backup changed. Verify this backup again."));
          if (err instanceof CoreError && err.code === "restore_conflict") {
            throw new Error(
              t(
                "Restore blocked. Keep both copies and stop automation until you reconcile pending orders, payments and charges.",
              ),
            );
          }
          if (
            err instanceof Error &&
            err.message === "Verify this backup again."
          )
            throw new Error(t("Verify this backup again."));
          if (
            !(err instanceof CoreError) ||
            err.status >= 500 ||
            err.status === 0
          )
            throw new Error(
              t(
                "Restore outcome unknown. Check the destination before trying again.",
              ),
            );
          throw err;
        } finally {
          applying.current = false;
        }
        if (signal.aborted) return;
        discardReview();
        setRestorePass("");
        onCompleted?.(t("Backup restored."));
        window.location.reload();
      };

      if (core.mode === "ready") {
        const ok = await stepUp.runWithStepUp(
          "system-restore",
          "*",
          doRestore,
          undefined,
          undefined,
          [
            {
              label: t("Archive"),
              value: file.name || "fased-backup.fasedbackup",
              mono: true,
            },
            {
              label: t("Databases"),
              value: String(verified.databaseCount),
              mono: true,
            },
          ],
        );
        if (!ok) return;
      } else {
        await doRestore();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Backup restore failed."),
      );
    } finally {
      setBusy(false);
    }
  }

  const disclosure = verified && backupDisclosure(verified);
  return (
    <>
      <Dialog
        title={
          mode === "backup" ? t("Encrypted backup") : t("Restore from backup")
        }
        onClose={onClose}
        className="sys-backup-modal"
      >
        {mode === "backup" ? (
          <form
            className="sys-backup-form"
            data-testid="system-backup-modal-form"
            onSubmit={(e) => void handleSubmitBackup(e)}
          >
            {recoveryKey ? (
              <div
                className="sys-recovery-box"
                data-testid="system-recovery-key-box"
              >
                <div className="settings-modal-row">
                  <strong className="sys-card-title">
                    <KeyRound size={13} aria-hidden="true" />
                    <span>{t("24-word recovery key")}</span>
                  </strong>
                  <div className="sys-action-row">
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => void handleCopyRecoveryKey()}
                    >
                      {copied ? (
                        <Check size={12} aria-hidden="true" />
                      ) : (
                        <Copy size={12} aria-hidden="true" />
                      )}
                      <span>{copied ? t("Copied") : t("Copy")}</span>
                    </button>
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => window.print()}
                    >
                      <span>{t("Print")}</span>
                    </button>
                    <button
                      type="button"
                      className="secondary"
                      onClick={() => {
                        setRecoveryKey(null);
                        setRecoverySaved(false);
                      }}
                    >
                      <span>{t("Use passphrase")}</span>
                    </button>
                  </div>
                </div>
                <ol className="sys-recovery-grid">
                  {recoveryKey.words.map((word, idx) => (
                    <li key={`${idx}-${word}`} className="mono">
                      <span className="subtle">{idx + 1}.</span> {word}
                    </li>
                  ))}
                </ol>
                <label className="sys-check-row">
                  <input
                    type="checkbox"
                    checked={recoverySaved}
                    data-testid="system-recovery-saved-checkbox"
                    onChange={(e) => setRecoverySaved(e.target.checked)}
                  />
                  <span>{t("I saved this recovery key offline")}</span>
                </label>
              </div>
            ) : (
              <div className="sys-field-stack">
                <div className="settings-modal-row">
                  <label htmlFor="sys-backup-passphrase">
                    {t("Backup passphrase")}
                  </label>
                  <button
                    type="button"
                    className="secondary"
                    data-testid="system-generate-recovery-key-btn"
                    disabled={busy}
                    onClick={() => void handleGenerateRecoveryKey()}
                  >
                    <KeyRound size={12} aria-hidden="true" />
                    <span>{t("Generate 24-word key")}</span>
                  </button>
                </div>
                <input
                  id="sys-backup-passphrase"
                  type="password"
                  autoComplete="new-password"
                  minLength={12}
                  placeholder={t("At least 12 characters")}
                  value={passphrase}
                  onChange={(e) => {
                    setPassphrase(e.target.value);
                    setError("");
                  }}
                />
                <label htmlFor="sys-backup-passphrase-confirm">
                  {t("Confirm passphrase")}
                </label>
                <input
                  id="sys-backup-passphrase-confirm"
                  type="password"
                  autoComplete="new-password"
                  minLength={12}
                  value={confirmPassphrase}
                  onChange={(e) => {
                    setConfirmPassphrase(e.target.value);
                    setError("");
                  }}
                />
              </div>
            )}

            <div className="sys-check-stack">
              <label className="sys-check-row">
                <input
                  type="checkbox"
                  checked={includeCustody}
                  disabled={status ? !status.custodyAvailable : false}
                  onChange={(e) => setIncludeCustody(e.target.checked)}
                />
                <span>{t("Include custody wallets & keys")}</span>
              </label>
              {includeCustody && (
                <label className="sys-check-row sys-check-indent">
                  <input
                    type="checkbox"
                    checked={excludeVaultKeys}
                    onChange={(e) => setExcludeVaultKeys(e.target.checked)}
                  />
                  <span>{t("Exclude cold Vault private keys")}</span>
                </label>
              )}
              <label className="sys-check-row">
                <input
                  type="checkbox"
                  checked={includeMarketData}
                  onChange={(e) => setIncludeMarketData(e.target.checked)}
                />
                <span>
                  {t("Include candle history")}
                  {status && status.marketDataBytes > 0
                    ? ` (${formatSystemBytes(status.marketDataBytes)})`
                    : ""}
                </span>
              </label>
            </div>

            {error && (
              <p className="tsk-error" role="alert">
                {error}
              </p>
            )}

            <div className="sys-modal-footer">
              <button
                type="button"
                className="secondary"
                disabled={busy}
                onClick={onClose}
              >
                {t("Cancel")}
              </button>
              <button
                type="submit"
                className="primary"
                data-testid="system-confirm-backup-btn"
                disabled={busy}
              >
                <Download size={13} aria-hidden="true" />
                <span>
                  {busy ? t("Encrypting…") : t("Download encrypted backup")}
                </span>
              </button>
            </div>
          </form>
        ) : (
          <div
            className="sys-backup-form"
            data-testid="system-restore-modal-body"
          >
            <form
              className="sys-field-stack"
              onSubmit={(e) => void handleVerifyRestore(e)}
            >
              <label htmlFor="sys-restore-file">{t("Backup file")}</label>
              {typeof location !== "undefined" &&
              location.hostname === "wails" ? (
                <button
                  type="button"
                  className="secondary"
                  id="sys-restore-file"
                  ref={nativeInput}
                  data-testid="system-restore-file-input"
                  disabled={restoreLocked}
                  onClick={async () => {
                    discardReview();
                    setBusy(true);
                    setFile(null);
                    setError("");
                    try {
                      setFile(await selectNativeArchive(core));
                    } catch {
                      setError(t("Select a .fasedbackup file."));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  {file?.name || t("Select a .fasedbackup file.")}
                </button>
              ) : (
                <input
                  ref={fileInput}
                  id="sys-restore-file"
                  type="file"
                  accept=".fasedbackup,application/octet-stream"
                  data-testid="system-restore-file-input"
                  disabled={restoreLocked}
                  onChange={(e) => {
                    const chosen = e.target.files?.[0] ?? null;
                    discardReview();
                    setFile(chosen);
                    setError("");
                  }}
                />
              )}
              <label htmlFor="sys-restore-passphrase">
                {t("Passphrase or 24-word recovery key")}
              </label>
              <input
                id="sys-restore-passphrase"
                type="password"
                autoComplete="off"
                data-testid="system-restore-passphrase-input"
                disabled={restoreLocked}
                value={restorePass}
                onChange={(e) => {
                  discardReview();
                  setRestorePass(e.target.value);
                  setError("");
                }}
              />
              {!verified && (
                <div className="sys-modal-footer">
                  <button
                    type="button"
                    className="secondary"
                    disabled={restoreLocked}
                    onClick={onClose}
                  >
                    {t("Cancel")}
                  </button>
                  <button
                    type="submit"
                    className="primary"
                    data-testid="system-verify-backup-btn"
                    disabled={restoreLocked || !file || !restorePass}
                  >
                    <ShieldCheck size={13} aria-hidden="true" />
                    <span>{busy ? t("Verifying…") : t("Verify backup")}</span>
                  </button>
                </div>
              )}
            </form>

            {verified && disclosure && (
              <div
                ref={summary}
                role="region"
                tabIndex={-1}
                aria-labelledby="sys-restore-summary-title"
                className="sys-verify-summary"
                data-testid="system-restore-verify-summary"
              >
                <div className="settings-modal-row">
                  <strong className="sys-card-title">
                    <LockKeyhole size={13} aria-hidden="true" />
                    <span id="sys-restore-summary-title">
                      {t("Verified backup")}
                    </span>
                  </strong>
                  <span className="pill sys-pill-ok mono">
                    {verified.format}
                  </span>
                </div>
                <dl className="settings-detail-kv">
                  <div>
                    <dt>{t("Version")}</dt>
                    <dd className="mono">{verified.version || "—"}</dd>
                  </div>
                  <div>
                    <dt>{t("Databases")}</dt>
                    <dd className="mono">{verified.databaseCount}</dd>
                  </div>
                  <div>
                    <dt>{t("App keys")}</dt>
                    <dd className="mono">{verified.appDekCount}</dd>
                  </div>
                  <div>
                    <dt>{t("Files")}</dt>
                    <dd className="mono">{verified.fileCount}</dd>
                  </div>
                  {verified.custodyMeta && disclosure.label && (
                    <>
                      <div>
                        <dt>{t("Vault private keys")}</dt>
                        <dd>{t(disclosure.label)}</dd>
                      </div>
                      <div>
                        <dt>{t("HD roots")}</dt>
                        <dd className="mono">{verified.custodyMeta.hdRoots}</dd>
                      </div>
                      <div>
                        <dt>{t("Solana wallets")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.solanaWallets}
                        </dd>
                      </div>
                      <div>
                        <dt>{t("EVM wallets")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.evmWallets}
                        </dd>
                      </div>
                      <div>
                        <dt>{t("Vault wallets")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.vaultWallets}
                        </dd>
                      </div>
                      <div>
                        <dt>{t("Lighter keys")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.lighterKeys ?? 0}
                        </dd>
                      </div>
                      <div>
                        <dt>{t("Hyperliquid keys")}</dt>
                        <dd className="mono">
                          {verified.custodyMeta.hyperliquidKeys}
                        </dd>
                      </div>
                    </>
                  )}
                </dl>
                <ul
                  id="sys-restore-warnings"
                  className="sys-warnings-list"
                  role="status"
                >
                  {disclosure.warnings.map((w, idx) => (
                    <li key={idx}>{t(w)}</li>
                  ))}
                </ul>
                <div id="sys-restore-digest-review" style={{ minWidth: 0 }}>
                  <span>
                    {t(
                      "Compare this SHA-256 with a trusted copy before restoring.",
                    )}
                  </span>
                  <code
                    dir="ltr"
                    className="mono"
                    data-testid="system-restore-archive-sha256"
                    style={{
                      display: "block",
                      overflowWrap: "anywhere",
                      whiteSpace: "normal",
                      userSelect: "all",
                    }}
                  >
                    {verified.archiveSha256}
                  </code>
                </div>
                <div className="sys-modal-footer">
                  <button
                    type="button"
                    className="secondary"
                    disabled={restoreLocked}
                    onClick={() => {
                      discardReview();
                      (nativeInput.current ?? fileInput.current)?.focus();
                    }}
                  >
                    <RotateCcw size={12} aria-hidden="true" />
                    <span>{t("Change file")}</span>
                  </button>
                  <button
                    type="button"
                    className="primary"
                    data-testid="system-apply-restore-btn"
                    aria-describedby="sys-restore-warnings sys-restore-digest-review"
                    disabled={restoreLocked}
                    onClick={() => void handleApplyRestore()}
                  >
                    <Upload size={13} aria-hidden="true" />
                    <span>
                      {busy ? t("Restoring…") : t("Restore & re-seal keys")}
                    </span>
                  </button>
                </div>
              </div>
            )}

            {error && (
              <p
                ref={restoreError}
                tabIndex={-1}
                className="tsk-error"
                role="alert"
              >
                {error}
              </p>
            )}
          </div>
        )}
      </Dialog>

      <StepUpModal
        mode={stepUp.stepUpMode}
        busy={busy}
        password={stepUp.stepUpPassword}
        confirmPassword={stepUp.stepUpPasswordConfirm}
        error={stepUp.stepUpError}
        securityPosture={null}
        passkeyEnabled={Boolean(status?.passkeyEnabled)}
        summary={stepUp.stepUpSummary}
        technicalDetails={stepUp.stepUpTechDetails}
        onPasswordChange={stepUp.setStepUpPassword}
        onConfirmPasswordChange={stepUp.setStepUpPasswordConfirm}
        onSubmit={stepUp.handleSubmitStepUp}
        onSubmitPasskey={stepUp.handleSubmitPasskeyStepUp}
        onClose={() => {
          if (mode === "restore") {
            discardReview();
            if (applying.current)
              setError(
                t(
                  "Restore outcome unknown. Check the destination before trying again.",
                ),
              );
          }
          backup.current?.abort();
          stepUp.closeStepUpModal();
        }}
        t={t}
      />
    </>
  );
}
