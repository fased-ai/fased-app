export type DesktopReleaseAssetView = {
  name: string;
  kind: "cli" | "desktop" | "installer" | "checksums";
  os: string;
  arch: string;
  url: string;
  sha256: string;
  bytes: number;
};

export type DesktopReleaseCheckView = {
  installedVersion: string;
  latestVersion: string;
  releaseTag: string;
  releaseUrl: string;
  updateAvailable: boolean;
  signed: boolean;
  manifestVerified?: boolean;
  platform: string;
  arch: string;
  assets: DesktopReleaseAssetView[];
  checkedAt: number;
};

const tagPrefix = "https://github.com/fased-ai/fased-app/releases/tag/";
const downloadPrefix =
  "https://github.com/fased-ai/fased-app/releases/download/";

export function readDesktopReleaseCheck(
  value: unknown,
): DesktopReleaseCheckView {
  const v = value as DesktopReleaseCheckView | null;
  if (
    !v ||
    typeof v.installedVersion !== "string" ||
    typeof v.latestVersion !== "string" ||
    !/^[0-9]+\.[0-9]+\.[0-9]+$/.test(v.latestVersion) ||
    (v.releaseTag !== `v${v.latestVersion}` &&
      v.releaseTag !== `v${v.latestVersion}-desktop`) ||
    typeof v.releaseUrl !== "string" ||
    !v.releaseUrl.startsWith(tagPrefix) ||
    typeof v.updateAvailable !== "boolean" ||
    typeof v.signed !== "boolean" ||
    (v.manifestVerified !== undefined &&
      typeof v.manifestVerified !== "boolean") ||
    typeof v.platform !== "string" ||
    typeof v.arch !== "string" ||
    !Array.isArray(v.assets) ||
    !Number.isSafeInteger(v.checkedAt) ||
    v.checkedAt < 0
  ) {
    throw new Error("Could not check desktop release feed.");
  }
  const downloadTagPrefix = `${downloadPrefix}${v.releaseTag}/`;
  for (const a of v.assets) {
    if (
      !a ||
      typeof a.name !== "string" ||
      a.name.length === 0 ||
      !["cli", "desktop", "installer", "checksums"].includes(a.kind) ||
      typeof a.os !== "string" ||
      typeof a.arch !== "string" ||
      typeof a.url !== "string" ||
      !a.url.startsWith(downloadTagPrefix) ||
      typeof a.sha256 !== "string" ||
      !/^[a-f0-9]{64}$/.test(a.sha256) ||
      !Number.isSafeInteger(a.bytes) ||
      a.bytes <= 0
    ) {
      throw new Error("Could not check desktop release feed.");
    }
  }
  return v;
}

export type SelfUpdatePhase =
  "idle" | "checking" | "applying" | "restarting" | "up_to_date" | "error";

export type SelfUpdateStatusView = {
  canApply: boolean;
  autoUpdateActive: boolean;
  reason?: string;
  phase: SelfUpdatePhase;
  currentVersion: string;
  targetVersion?: string;
  lastCheckedAt?: number;
  lastAttemptAt?: number;
  lastAppliedAt?: number;
  lastError?: string;
  rolledBack?: boolean;
  signatureVerified?: boolean;
  restarting?: boolean;
};

const VALID_SELF_UPDATE_PHASES = new Set<SelfUpdatePhase>([
  "idle",
  "checking",
  "applying",
  "restarting",
  "up_to_date",
  "error",
]);

export function readSelfUpdateStatus(value: unknown): SelfUpdateStatusView {
  const v = value as Partial<SelfUpdateStatusView> | null;
  if (
    !v ||
    typeof v.canApply !== "boolean" ||
    typeof v.autoUpdateActive !== "boolean" ||
    typeof v.phase !== "string" ||
    !VALID_SELF_UPDATE_PHASES.has(v.phase as SelfUpdatePhase) ||
    typeof v.currentVersion !== "string"
  ) {
    throw new Error("Could not read self-update status.");
  }
  return {
    canApply: v.canApply,
    autoUpdateActive: v.autoUpdateActive,
    reason: typeof v.reason === "string" ? v.reason : undefined,
    phase: v.phase as SelfUpdatePhase,
    currentVersion: v.currentVersion,
    targetVersion:
      typeof v.targetVersion === "string" ? v.targetVersion : undefined,
    lastCheckedAt:
      typeof v.lastCheckedAt === "number" ? v.lastCheckedAt : undefined,
    lastAttemptAt:
      typeof v.lastAttemptAt === "number" ? v.lastAttemptAt : undefined,
    lastAppliedAt:
      typeof v.lastAppliedAt === "number" ? v.lastAppliedAt : undefined,
    lastError: typeof v.lastError === "string" ? v.lastError : undefined,
    rolledBack: v.rolledBack === true,
    signatureVerified: v.signatureVerified === true,
    restarting: v.restarting === true,
  };
}

export function isDevBuildVersion(version: string): boolean {
  const clean = version.trim().replace(/^v/i, "");
  return (
    clean.startsWith("0.0.0") ||
    /^[0-9]+\.[0-9]+\.[0-9]+-dev(?:[.+]|$)/i.test(clean)
  );
}

export function formatByteSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  if (bytes >= 1024) {
    return `${Math.round(bytes / 1024)} KB`;
  }
  return `${bytes} B`;
}
