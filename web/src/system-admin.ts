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
}

type SystemRequestClient = {
  request: <T = unknown>(
    path: string,
    method?: string,
    body?: unknown,
  ) => Promise<T>;
};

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

export async function requestSystemBackup(
  core: SystemRequestClient,
): Promise<SystemBackupEnvelope> {
  return core.request<SystemBackupEnvelope>(
    "system/backup?envelope=json",
    "POST",
  );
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
