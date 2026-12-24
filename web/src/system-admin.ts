import { CoreError, type useCore } from "./core";

export interface SystemSignerDoctor {
  connected: boolean;
  locked: boolean;
  kekProtection?: string;
  ownerAuthEnforced: boolean;
  passkeyCount: number;
  auditCount: number;
  auditAnchorValid: boolean;
  error?: string;
}

export interface SystemSQLiteReport {
  name: string;
  exists: boolean;
  healthy: boolean;
  bytes: number;
  walBytes: number;
  quickCheck: string;
}

export interface SystemDoctorView {
  version: string;
  os: string;
  arch: string;
  uptimeSec: number;
  dataDirPrivate: boolean;
  diskFreeBytes?: number;
  signer: SystemSignerDoctor;
  databases: SystemSQLiteReport[];
  healthy: boolean;
  warnings?: string[];
  checkedAt: number;
}

export interface SystemAuditEntry {
  id: number;
  createdAt: number;
  eventType: string;
  actor: string;
  subject?: string;
  outcome: string;
  detail?: string;
}

export interface SystemAuditLogView {
  chainValid: boolean;
  chainError?: string;
  totalEntries: number;
  entries: SystemAuditEntry[];
}

export interface SystemBackupStatus {
  lastBackupAt?: number;
  lastBackupMode?: string;
  lastBackupCustody: boolean;
  lastBackupVersion?: string;
  lastWalletCount: number;
  currentWalletCount: number;
  walletsCreatedSince: number;
  staleWarning: boolean;
  staleReason?: string;
  estimatedBytes: number;
  marketDataBytes: number;
  custodyAvailable: boolean;
  custodyLocked: boolean;
  passkeyEnabled: boolean;
}

export interface RecoveryKeyResponse {
  recoveryKey: string;
  words: string[];
  entropyBits: number;
}

export interface SystemBackupCustodyMeta {
  solanaWallets: number;
  hdRoots: number;
  evmWallets: number;
  hyperliquidKeys: number;
  vaultWallets: number;
  vaultKeysExcluded?: boolean;
}

export interface SystemBackupVerifyResult {
  valid: boolean;
  format: string;
  version: string;
  createdAt: number;
  mode: string;
  fileCount: number;
  databaseCount: number;
  appDekCount: number;
  custodyIncluded: boolean;
  vaultKeysExcluded?: boolean;
  marketDataIncluded?: boolean;
  hasAiVault: boolean;
  custodyMeta?: SystemBackupCustodyMeta;
  warnings?: string[];
  files?: string[];
}

export interface SystemBackupRestoreResult {
  restored: boolean;
  format: string;
  version: string;
  fileCount: number;
  appDeksResealed: number;
  custodyRestored: boolean;
  custodyMeta?: SystemBackupCustodyMeta;
  reloadRequired: boolean;
}

export interface FullBackupRequest {
  passphrase: string;
  includeCustody: boolean;
  excludeVaultKeys?: boolean;
  includeMarketData?: boolean;
}

type SystemRequestClient = Pick<ReturnType<typeof useCore>, "rawFetch">;

async function postArchive(
  core: SystemRequestClient,
  route: string,
  body: Blob | string,
  headers: Record<string, string>,
  fallback: string,
) {
  const response = await core.rawFetch(route, {
    method: "POST",
    headers,
    body,
  });
  if (!response.ok) {
    throw CoreError.fromResponse(
      response.status,
      await response.json().catch(() => null),
      fallback,
    );
  }
  return response;
}

export function parseAttachmentFilename(
  contentDisposition: string | null,
  fallback: string,
): string {
  if (!contentDisposition) return fallback;
  const match = contentDisposition.match(/filename="([^"]+)"/i);
  if (match && match[1]) return match[1];
  const bare = contentDisposition.match(/filename=([^;\s]+)/i);
  if (bare && bare[1]) return bare[1].replace(/^"|"$/g, "");
  return fallback;
}

export async function downloadSystemBackup(
  core: SystemRequestClient,
  options:
    | ({ mode: "full"; stepUpToken?: string } & FullBackupRequest)
    | { mode: "zero_secrets"; includeMarketData?: boolean },
) {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  const full = options.mode === "full";
  if (full && options.stepUpToken)
    headers["X-Fased-Step-Up"] = options.stepUpToken;
  const body = {
    mode: options.mode,
    includeMarketData: Boolean(options.includeMarketData),
    ...(full && {
      passphrase: options.passphrase,
      includeCustody: options.includeCustody,
      excludeVaultKeys: Boolean(options.excludeVaultKeys),
    }),
  };
  const response = await postArchive(
    core,
    "system/backup",
    JSON.stringify(body),
    headers,
    full ? "Encrypted backup failed." : "Zero-secrets export failed.",
  );
  const format = full ? "fased-backup/2" : "fased-backup/1-zero-secrets";
  const type = full ? "application/octet-stream" : "application/gzip";
  if (
    response.status !== 200 ||
    response.headers.get("X-Fased-Backup-Format") !== format ||
    response.headers.get("Content-Type")?.split(";")[0].trim().toLowerCase() !==
      type
  )
    throw new Error("Invalid backup download");
  const blob = await response.blob();
  const length = response.headers.get("Content-Length");
  if (
    !blob.size ||
    (length !== null &&
      !response.headers.has("Content-Encoding") &&
      Number(length) !== blob.size)
  )
    throw new Error("Invalid backup download");
  const filename = parseAttachmentFilename(
    response.headers.get("Content-Disposition"),
    full ? "fased-backup.fasedbackup" : "fased-state.tar.gz",
  );
  triggerBrowserDownload(blob, filename);
  return { filename, bytes: blob.size };
}

type RestoreOptions = { stepUpToken?: string; claimCode?: string };

async function uploadBackup(
  core: SystemRequestClient,
  file: Blob & { name?: string },
  passphrase: string,
  apply: boolean,
  options?: RestoreOptions,
) {
  const headers: Record<string, string> = {
    "Content-Type": "application/octet-stream",
    "X-Fased-Backup-Passphrase": passphrase,
  };
  if (file.name) headers["X-Fased-Backup-Filename"] = file.name;
  if (options?.claimCode) headers["X-Fased-Claim-Code"] = options.claimCode;
  if (apply && options?.stepUpToken)
    headers["X-Fased-Step-Up"] = options.stepUpToken;
  const failure = apply
    ? "Backup restore failed."
    : "Backup verification failed.";
  const response = await postArchive(
    core,
    apply ? "system/restore" : "system/restore/verify",
    file,
    headers,
    failure,
  );
  const result = await response.json();
  if (result?.[apply ? "restored" : "valid"] !== true) throw new Error(failure);
  return result;
}

export function verifySystemBackupFile(
  core: SystemRequestClient,
  file: Blob & { name?: string },
  passphrase: string,
  claimCode?: string,
): Promise<SystemBackupVerifyResult> {
  return uploadBackup(core, file, passphrase, false, { claimCode });
}

export function restoreSystemBackupFile(
  core: SystemRequestClient,
  file: Blob & { name?: string },
  passphrase: string,
  options?: RestoreOptions,
): Promise<SystemBackupRestoreResult> {
  return uploadBackup(core, file, passphrase, true, options);
}

export function triggerBrowserDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function formatSystemUptime(sec: number): string {
  if (!Number.isFinite(sec) || sec < 60)
    return `${Math.max(0, Math.floor(sec || 0))}s`;
  const mins = Math.floor(sec / 60);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 48) return `${hours}h ${mins % 60}m`;
  const days = Math.floor(hours / 24);
  return `${days}d ${hours % 24}h`;
}

export function formatSystemBytes(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes >= 1024 * 1024 * 1024) {
    return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
  }
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  if (bytes >= 1024) {
    return `${(bytes / 1024).toFixed(1)} KB`;
  }
  return `${Math.round(bytes)} B`;
}

export function formatBackupAge(
  timestampMs?: number,
  nowMs = Date.now(),
): string {
  if (!timestampMs || !Number.isFinite(timestampMs) || timestampMs <= 0) {
    return "";
  }
  const diffSec = Math.max(0, Math.floor((nowMs - timestampMs) / 1000));
  if (diffSec < 60) return "< 1m";
  const mins = Math.floor(diffSec / 60);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 48) return `${hours}h`;
  const days = Math.floor(hours / 24);
  return `${days}d`;
}
