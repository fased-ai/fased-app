import { CoreError } from "./core";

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

export interface SystemBackupEnvelope {
  filename: string;
  contentType: string;
  bytes: number;
  contentBase64: string;
  custodyVaultIncluded: boolean;
  zeroSecrets?: boolean;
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

type SystemRequestClient = {
  request: <T = unknown>(
    path: string,
    method?: string,
    body?: unknown,
  ) => Promise<T>;
  rawFetch?: (route: string, init?: RequestInit) => Promise<Response>;
};

async function throwCoreResponseError(
  response: Response,
  fallbackMessage: string,
): Promise<never> {
  let msg = fallbackMessage;
  let code: string | undefined;
  let bindingDigest: string | undefined;
  let action: string | undefined;
  let walletId: string | undefined;
  try {
    const data = (await response.json()) as Record<string, unknown>;
    if (typeof data.error === "string" && data.error) msg = data.error;
    if (typeof data.code === "string") code = data.code;
    if (typeof data.bindingDigest === "string")
      bindingDigest = data.bindingDigest;
    if (typeof data.action === "string") action = data.action;
    if (typeof data.walletId === "string") walletId = data.walletId;
  } catch {
    /* non-JSON response */
  }
  throw new CoreError(
    msg,
    response.status,
    code,
    bindingDigest,
    action,
    walletId,
  );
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

export async function fetchSystemDoctor(
  core: SystemRequestClient,
): Promise<SystemDoctorView> {
  return core.request<SystemDoctorView>("system/doctor", "GET");
}

export async function fetchSystemAuditLog(
  core: SystemRequestClient,
  limit = 50,
): Promise<SystemAuditLogView> {
  return core.request<SystemAuditLogView>(
    `system/audit-log?limit=${encodeURIComponent(String(limit))}`,
    "GET",
  );
}

export async function fetchBackupStatus(
  core: SystemRequestClient,
): Promise<SystemBackupStatus> {
  return core.request<SystemBackupStatus>("system/backup/status", "GET");
}

export async function generateRecoveryKey(
  core: SystemRequestClient,
): Promise<RecoveryKeyResponse> {
  return core.request<RecoveryKeyResponse>(
    "system/backup/recovery-key",
    "POST",
  );
}

export async function requestSystemBackup(
  core: SystemRequestClient,
): Promise<SystemBackupEnvelope> {
  return core.request<SystemBackupEnvelope>(
    "system/backup?envelope=json",
    "POST",
  );
}

export async function downloadEncryptedBackup(
  core: SystemRequestClient,
  opts: FullBackupRequest,
  stepUpToken?: string,
): Promise<{ filename: string; bytes: number; custodyIncluded: boolean }> {
  const fetcher =
    core.rawFetch ??
    ((route: string, init?: RequestInit) => fetch(`/api/v1/${route}`, init));
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  if (stepUpToken) headers["X-Fased-Step-Up"] = stepUpToken;
  const response = await fetcher("system/backup", {
    method: "POST",
    headers,
    body: JSON.stringify({
      mode: "full",
      passphrase: opts.passphrase,
      includeCustody: opts.includeCustody,
      excludeVaultKeys: Boolean(opts.excludeVaultKeys),
      includeMarketData: Boolean(opts.includeMarketData),
    }),
  });
  if (!response.ok) {
    await throwCoreResponseError(response, "Encrypted backup failed.");
  }
  const blob = await response.blob();
  const filename = parseAttachmentFilename(
    response.headers.get("Content-Disposition"),
    "fased-backup.fasedbackup",
  );
  const custodyIncluded =
    response.headers.get("X-Fased-Custody-Included") === "true";
  triggerBrowserDownload(blob, filename);
  return { filename, bytes: blob.size, custodyIncluded };
}

export async function downloadZeroSecretsBackup(
  core: SystemRequestClient,
  includeMarketData = false,
): Promise<{ filename: string; bytes: number }> {
  const fetcher =
    core.rawFetch ??
    ((route: string, init?: RequestInit) => fetch(`/api/v1/${route}`, init));
  const response = await fetcher("system/backup", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      mode: "zero_secrets",
      includeMarketData,
    }),
  });
  if (!response.ok) {
    await throwCoreResponseError(response, "Zero-secrets export failed.");
  }
  const blob = await response.blob();
  const filename = parseAttachmentFilename(
    response.headers.get("Content-Disposition"),
    "fased-state.tar.gz",
  );
  triggerBrowserDownload(blob, filename);
  return { filename, bytes: blob.size };
}

export async function verifySystemBackupFile(
  core: SystemRequestClient,
  file: Blob & { name?: string },
  passphrase: string,
  claimCode?: string,
): Promise<SystemBackupVerifyResult> {
  const fetcher =
    core.rawFetch ??
    ((route: string, init?: RequestInit) => fetch(`/api/v1/${route}`, init));
  const headers: Record<string, string> = {
    "Content-Type": "application/octet-stream",
    "X-Fased-Backup-Passphrase": passphrase,
  };
  if (file.name) headers["X-Fased-Backup-Filename"] = file.name;
  if (claimCode) headers["X-Fased-Claim-Code"] = claimCode;
  const response = await fetcher("system/restore/verify", {
    method: "POST",
    headers,
    body: file,
  });
  if (!response.ok) {
    await throwCoreResponseError(response, "Backup verification failed.");
  }
  return (await response.json()) as SystemBackupVerifyResult;
}

export async function restoreSystemBackupFile(
  core: SystemRequestClient,
  file: Blob & { name?: string },
  passphrase: string,
  options?: { stepUpToken?: string; claimCode?: string },
): Promise<SystemBackupRestoreResult> {
  const fetcher =
    core.rawFetch ??
    ((route: string, init?: RequestInit) => fetch(`/api/v1/${route}`, init));
  const headers: Record<string, string> = {
    "Content-Type": "application/octet-stream",
    "X-Fased-Backup-Passphrase": passphrase,
  };
  if (file.name) headers["X-Fased-Backup-Filename"] = file.name;
  if (options?.stepUpToken) headers["X-Fased-Step-Up"] = options.stepUpToken;
  if (options?.claimCode) headers["X-Fased-Claim-Code"] = options.claimCode;
  const response = await fetcher("system/restore", {
    method: "POST",
    headers,
    body: file,
  });
  if (!response.ok) {
    await throwCoreResponseError(response, "Backup restore failed.");
  }
  return (await response.json()) as SystemBackupRestoreResult;
}

export async function fetchSupportBundle(
  core: SystemRequestClient,
): Promise<Record<string, unknown>> {
  return core.request<Record<string, unknown>>("system/support-bundle", "GET");
}

export function decodeBase64ToBytes(b64: string): Uint8Array<ArrayBuffer> {
  const binary = atob(b64);
  const bytes = new Uint8Array(new ArrayBuffer(binary.length));
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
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
