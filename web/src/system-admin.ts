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
  workers?: Record<
    string,
    {
      state: string;
      lastSuccess?: number;
      lastFailure?: number;
      deadline?: number;
      nextCheck?: number;
    }
  >;
  taskWorker?: {
    state:
      "idle" | "running" | "draining" | "stopped" | "stalled" | "unavailable";
    active: number;
  };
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
  lighterKeys?: number;
  vaultWallets: number;
  vaultKeysExcluded?: boolean;
}

export interface SystemBackupVerifyResult {
  archiveSha256: string;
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
  warnings?: string[];
}

export interface FullBackupRequest {
  passphrase: string;
  includeCustody: boolean;
  excludeVaultKeys?: boolean;
  includeMarketData?: boolean;
}

type SystemRequestClient = Pick<ReturnType<typeof useCore>, "rawFetch"> & {
  instanceId?: string;
  request?: Pick<ReturnType<typeof useCore>["request"], "sessionEpoch">;
};

async function postArchive(
  core: SystemRequestClient,
  route: string,
  body: Blob | string | null,
  headers: Record<string, string>,
  fallback: string,
  signal?: AbortSignal,
) {
  const response = await core.rawFetch(route, {
    method: "POST",
    headers,
    body,
    signal,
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

export function validNewBackupPassphrase(passphrase: string) {
  return (
    Array.from(passphrase).length >= 12 &&
    /[^\p{White_Space}]/u.test(passphrase) &&
    !/\p{Surrogate}/u.test(passphrase)
  );
}

export async function downloadSystemBackup(
  core: SystemRequestClient,
  options:
    | ({ mode: "full"; stepUpToken?: string } & FullBackupRequest)
    | { mode: "zero_secrets"; includeMarketData?: boolean },
  signal?: AbortSignal,
) {
  signal?.throwIfAborted();
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  const full = options.mode === "full";
  const nativeSave =
    full &&
    typeof location !== "undefined" &&
    location.hostname === "wails" &&
    location.protocol === "wails:";
  if (nativeSave) headers["X-Fased-Native-Save"] = "1";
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
  // Core limits the complete UTF-8 JSON request, including escaping and flags.
  const json = JSON.stringify(body);
  if (new TextEncoder().encode(json).byteLength > 16 * 1024)
    throw new Error("Backup request is too large. Use a shorter passphrase.");
  const response = await postArchive(
    core,
    "system/backup",
    json,
    headers,
    full ? "Encrypted backup failed." : "Zero-secrets export failed.",
    signal,
  );
  signal?.throwIfAborted();
  if (nativeSave) {
    if (
      response.status !== 200 ||
      response.headers.get("Content-Type") !== "application/json"
    )
      throw new Error("Invalid backup download");
    const receipt = await response.json();
    signal?.throwIfAborted();
    if (
      typeof receipt?.filename !== "string" ||
      !/^[^/\\]+\.fasedbackup$/i.test(receipt.filename) ||
      !Number.isSafeInteger(receipt.bytes) ||
      receipt.bytes <= 0 ||
      receipt.bytes > 4160 * 1024 * 1024 ||
      typeof receipt.sha256 !== "string" ||
      !/^[0-9a-f]{64}$/.test(receipt.sha256)
    )
      throw new Error("Invalid backup download");
    return {
      filename: receipt.filename as string,
      bytes: receipt.bytes as number,
    };
  }
  const format = full ? "fased-backup/2" : "fased-backup/1-zero-secrets";
  const type = full ? "application/octet-stream" : "application/gzip";
  if (
    response.status !== 200 ||
    response.headers.get("X-Fased-Backup-Format") !== format ||
    response.headers.get("Content-Type")?.split(";")[0].trim().toLowerCase() !==
      type
  )
    throw new Error("Invalid backup download");
  // Fetch decodes compressed bodies. Only an identity Content-Length
  // measures the same bytes as the downloaded archive.
  const archive = response.headers.get("X-Fased-Archive-Bytes");
  const encoding = response.headers.get("Content-Encoding")?.toLowerCase();
  const length =
    !encoding || encoding === "identity"
      ? response.headers.get("Content-Length")
      : null;
  const expected = archive ?? length;
  if (
    !expected ||
    !/^[1-9][0-9]*$/.test(expected) ||
    (length !== null && length !== expected)
  )
    throw new Error("Invalid backup download");
  const blob = await response.blob();
  signal?.throwIfAborted();
  if (String(blob.size) !== expected)
    throw new Error("Invalid backup download");
  const filename = parseAttachmentFilename(
    response.headers.get("Content-Disposition"),
    full ? "fased-backup.fasedbackup" : "fased-state.tar.gz",
  );
  triggerBrowserDownload(blob, filename);
  return { filename, bytes: blob.size };
}

export type BackupInput =
  | (Blob & { name?: string })
  | { selection: string; name: string; size: number };
export async function selectNativeArchive(
  core: SystemRequestClient,
): Promise<BackupInput | null> {
  const response = await core.rawFetch("installation/backup-file", {
    method: "POST",
  });
  if (response.status === 204) return null;
  if (!response.ok) throw new Error("Select a .fasedbackup file.");
  const { selection, name, size } = await response.json();
  if (
    typeof selection !== "string" ||
    !selection ||
    typeof name !== "string" ||
    !Number.isSafeInteger(size) ||
    size <= 0
  )
    throw new Error("Invalid backup file size.");
  return { selection, name, size };
}
type RestoreOptions = { stepUpToken?: string; claimCode?: string };

// Keep verification local to this page. Neither a serialized response nor
// another File with identical metadata authorizes a replacement upload.
const verifiedArchives = new WeakMap<
  SystemBackupVerifyResult,
  {
    file: BackupInput;
    digest: string;
    passphrase: string;
    claimCode?: string;
    rawFetch: SystemRequestClient["rawFetch"];
    instanceId?: string;
    epoch?: number;
    review?: AbortSignal;
  }
>();

async function uploadBackup(
  core: SystemRequestClient,
  file: BackupInput,
  passphrase: string,
  digest: string | undefined,
  options?: RestoreOptions,
  signal?: AbortSignal,
) {
  const headers: Record<string, string> = {
    "Content-Type": "application/octet-stream",
  };
  const apply = digest !== undefined;
  if (digest) headers["X-Fased-Archive-SHA256"] = digest;
  // Match Core's 4 GiB extraction limit plus 64 MiB archive overhead.
  if (!file.size || file.size > 4160 * 1024 * 1024)
    throw new Error("Invalid backup file size.");
  if (!passphrase || /\p{Surrogate}/u.test(passphrase))
    throw new Error("Invalid backup passphrase.");
  // Fetch rejects Unicode header values and strips leading/trailing spaces.
  if (/^[ -~]+$/.test(passphrase) && passphrase.trim() === passphrase) {
    headers["X-Fased-Backup-Passphrase"] = passphrase;
  } else {
    const bytes = new TextEncoder().encode(passphrase);
    headers["X-Fased-Backup-Passphrase-B64"] = btoa(
      Array.from(bytes, (byte) => String.fromCharCode(byte)).join(""),
    );
  }
  if (options?.claimCode) headers["X-Fased-Claim-Code"] = options.claimCode;
  if (apply && options?.stepUpToken)
    headers["X-Fased-Step-Up"] = options.stepUpToken;
  const failure = apply
    ? "Backup restore failed."
    : "Backup verification failed.";
  if ("selection" in file)
    headers["X-Fased-Archive-Selection"] = file.selection;
  const response = await postArchive(
    core,
    apply ? "system/restore" : "system/restore/verify",
    "selection" in file ? null : file,
    headers,
    failure,
    signal,
  );
  const result = await response.json();
  if (result?.[apply ? "restored" : "valid"] !== true) throw new Error(failure);
  return result;
}

export async function verifySystemBackupFile(
  core: SystemRequestClient,
  file: BackupInput,
  passphrase: string,
  claimCode?: string,
  review?: AbortSignal,
): Promise<SystemBackupVerifyResult> {
  review?.throwIfAborted();
  const { instanceId, rawFetch } = core;
  const epoch = core.request?.sessionEpoch();
  const result = await uploadBackup(
    core,
    file,
    passphrase,
    undefined,
    {
      claimCode,
    },
    review,
  );
  review?.throwIfAborted();
  if (epoch !== core.request?.sessionEpoch())
    throw new Error("Verify this backup again.");
  const digest = result.archiveSha256;
  if (typeof digest !== "string" || !/^[0-9a-f]{64}$/.test(digest))
    throw new Error("Backup verification failed.");
  verifiedArchives.set(result, {
    file,
    digest,
    passphrase,
    claimCode,
    rawFetch,
    instanceId,
    epoch,
    review,
  });
  return result;
}

export async function restoreSystemBackupFile(
  core: SystemRequestClient,
  file: BackupInput,
  passphrase: string,
  options: RestoreOptions & { verified: SystemBackupVerifyResult },
): Promise<SystemBackupRestoreResult> {
  const { verified } = options;
  const bound = verifiedArchives.get(verified);
  if (
    !bound ||
    bound.review?.aborted ||
    bound.file !== file ||
    bound.rawFetch !== core.rawFetch ||
    bound.instanceId !== core.instanceId ||
    bound.epoch !== core.request?.sessionEpoch() ||
    bound.passphrase !== passphrase ||
    bound.claimCode !== options.claimCode ||
    bound.digest !== verified.archiveSha256
  )
    throw new Error("Verify this backup again.");
  verifiedArchives.delete(verified);
  const checkLogin = () => {
    if (bound.epoch !== core.request?.sessionEpoch())
      throw new Error(
        "Restore outcome unknown. Check the destination before trying again.",
      );
  };
  let result: SystemBackupRestoreResult;
  try {
    result = await uploadBackup(core, file, passphrase, bound.digest, options);
  } catch (err) {
    checkLogin();
    // A pre-restore authentication challenge is the only safe continuation.
    if (
      err instanceof CoreError &&
      (err.code === "step_up_required" ||
        err.code === "owner_password_required")
    )
      verifiedArchives.set(verified, bound);
    throw err;
  }
  checkLogin();
  return result;
}

export function triggerBrowserDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  try {
    document.body.appendChild(link);
    link.click();
  } finally {
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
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
