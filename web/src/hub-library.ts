import type { LabScript } from "./quantlab-desk";
import { slugifyScriptId } from "./quantlab-desk";
import type { TaskComposerDraftSeed } from "./pages/TaskComposerModal";

export type CoreRequester = {
  request: <T>(path: string, method?: string, body?: unknown) => Promise<T>;
};

export type HubSATBond = {
  amountSat: number;
  status: string;
};

export type HubPackage = {
  paperReplay?: { status: string; reason: string };
  id: string;
  name: string;
  kind:
    | "fasedscript"
    | "task_flow"
    | "watchlist_pack"
    | "desk_blueprint"
    | "skill"
    | "wen_curve"
    | string;
  version: string;
  authorPubKeyHex: string;
  authorName?: string;
  maintainerPubKeyHex?: string;
  maintainerSignatureHex?: string;
  description?: string;
  category?: string;
  priceMonthlyUsd?: number;
  priceMonthlyFcod?: number;
  platformFeePct?: number;
  verified4Gate?: boolean;
  trustTier?: "builtin" | "maintainer_verified" | "self_signed" | string;
  payload: string;
  payloadSha256: string;
  signatureHex: string;
  satBond?: HubSATBond;
  verified: boolean;
  installed: boolean;
  deployedId?: string;
  deployedTarget?: string;
  deployedSummary?: string;
  createdAt: number;
};

export type HubPackageVersion = {
  packageId: string;
  version: string;
  authorPubKeyHex: string;
  maintainerPubKeyHex?: string;
  maintainerSignatureHex?: string;
  trustTier: string;
  description?: string;
  payloadSha256: string;
  signatureHex: string;
  createdAt: number;
};

export type HubDiffLine = {
  kind: "ctx" | "add" | "del";
  oldLine?: number;
  newLine?: number;
  text: string;
};

export type HubPackageDiff = {
  packageId: string;
  version: string;
  trustTier: string;
  baseLabel: string;
  targetLabel: string;
  against: string;
  changed: boolean;
  additions: number;
  deletions: number;
  lines: HubDiffLine[];
  basePayload?: string;
  targetPayload: string;
};

export type HubListView = {
  wenHeld: boolean;
  satStatus: string;
  packages: HubPackage[];
  fixtureMode: boolean;
};

export type HubSource = {
  id: string;
  name: string;
  repo?: string;
  indexUrl: string;
  enabled: boolean;
  builtIn?: boolean;
  lastSyncedAt?: number;
  lastStatus?: string;
  lastCount?: number;
};

export type HubSyncResult = {
  added?: number;
  endpoint: string;
  mode: string;
  total: number;
  synced: number;
  skipped: number;
  rejected: number;
  warning?: string;
  sources?: HubSource[];
  packages: HubPackage[];
};

export type HubInstalledWENCurve = {
  hubPackageId: string;
  name: string;
  preset?: string;
  regime?: string;
  version?: string;
  authorPubKeyHex?: string;
  weights: number[];
};

export type ScriptBundleV1 = {
  schema: "fased-script/1";
  id: string;
  name: string;
  category: string;
  description?: string;
  source: string;
};

export function listHubPackages(core: CoreRequester): Promise<HubListView> {
  return core.request<HubListView>("hub/packages");
}

export function listHubSources(
  core: CoreRequester,
): Promise<{ sources: HubSource[]; count: number }> {
  return core.request<{ sources: HubSource[]; count: number }>("hub/sources");
}

export function saveHubSource(
  core: CoreRequester,
  input: {
    id?: string;
    name?: string;
    indexUrl: string;
    enabled?: boolean;
  },
): Promise<HubSource> {
  return core.request<HubSource>("hub/sources", "POST", input);
}

export function deleteHubSource(
  core: CoreRequester,
  id: string,
): Promise<{ deleted: string }> {
  return core.request<{ deleted: string }>(
    `hub/sources?id=${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export function hubSyncNotice(
  result: Pick<HubSyncResult, "added" | "packages" | "mode">,
  t: (key: string) => string,
) {
  const count = result.packages.length;
  if (result.mode === "github_offline") return `${t("Hub cached")}: ${count}`;
  const total = `${count} ${t("total")}`;
  return result.added == null
    ? total
    : `${result.added} ${t("new")} · ${total}`;
}

export function syncHubCatalog(
  core: CoreRequester,
  sourceUrl?: string,
): Promise<HubSyncResult> {
  return core.request<HubSyncResult>(
    "hub/sync",
    "POST",
    sourceUrl?.trim() ? { sourceUrl: sourceUrl.trim() } : {},
  );
}

export function listInstalledHubWenCurves(
  core: CoreRequester,
): Promise<{ curves: HubInstalledWENCurve[]; count: number }> {
  return core.request<{ curves: HubInstalledWENCurve[]; count: number }>(
    "hub/wen-curves",
  );
}

export function listHubPackageVersions(
  core: CoreRequester,
  id: string,
): Promise<{
  packageId: string;
  currentVersion: string;
  trustTier: string;
  versions: HubPackageVersion[];
}> {
  return core.request(`hub/versions?id=${encodeURIComponent(id)}`);
}

export function getHubPackageDiff(
  core: CoreRequester,
  id: string,
  opts?: { version?: string; against?: "local" | "previous" },
): Promise<HubPackageDiff> {
  const qs = new URLSearchParams({ id });
  if (opts?.version) qs.set("version", opts.version);
  if (opts?.against) qs.set("against", opts.against);
  return core.request<HubPackageDiff>(`hub/diff?${qs.toString()}`);
}

export function hubTrustTierBadge(
  pkg: Pick<HubPackage, "trustTier" | "maintainerSignatureHex">,
  t: (key: string) => string,
): { label: string; tone: "verified" | "builtin" | "self" } {
  const tier = String(pkg.trustTier || "")
    .trim()
    .toLowerCase();
  if (tier === "builtin") {
    return { label: t("Built-in"), tone: "builtin" };
  }
  if (tier === "maintainer_verified") {
    return { label: t("Maintainer-verified"), tone: "verified" };
  }
  return { label: t("Self-signed"), tone: "self" };
}

export function formatSignedHubPackageJson(pkg: HubPackage): string {
  return JSON.stringify(
    {
      id: pkg.id,
      kind: pkg.kind,
      name: pkg.name,
      version: pkg.version,
      authorName: pkg.authorName || "Community Author",
      description: pkg.description || "",
      category: pkg.category || "trading",
      verified4Gate: Boolean(pkg.verified4Gate),
      authorPubKeyHex: pkg.authorPubKeyHex,
      ...(pkg.maintainerPubKeyHex
        ? { maintainerPubKeyHex: pkg.maintainerPubKeyHex }
        : {}),
      ...(pkg.maintainerSignatureHex
        ? { maintainerSignatureHex: pkg.maintainerSignatureHex }
        : {}),
      payload: pkg.payload,
      payloadSha256: pkg.payloadSha256,
      signatureHex: pkg.signatureHex,
    },
    null,
    2,
  );
}

export function buildGitHubHubSubmissionUrl(
  pkg: Pick<HubPackage, "id" | "kind" | "name">,
): string {
  const folder =
    pkg.kind === "task_flow"
      ? "workflows"
      : pkg.kind === "wen_curve"
        ? "curves"
        : "scripts";
  const filename = encodeURIComponent(`packages/${folder}/${pkg.id}.json`);
  const summary = encodeURIComponent(`Add ${pkg.name} (${pkg.id})`);
  return `https://github.com/fased-ai/fased-hub/new/main?filename=${filename}&message=${summary}`;
}

export type WorkflowBindingSlots = {
  venues?: string[];
  feeds?: string[];
  scripts?: string[];
  ai?: "none" | "optional" | "required" | string;
};

export type WorkflowCapabilities = {
  usesAi: boolean;
  deterministicOnly: boolean;
  venues?: string[];
  subtypes?: string[];
  nodeCount: number;
  requiresRuleAudit?: boolean;
  hasStoryRiskCap?: boolean;
};

export type ForkOrigin = {
  packageId: string;
  version: string;
  sha256: string;
  author?: string;
};

export type QuantLab4GateProof = {
  passed: boolean;
  sharpe?: number;
  maxDrawdownPct?: number;
  winRatePct?: number;
  generatedAt: number;
};

export type PaperJournalProof = {
  windowDays: number;
  tradeCount: number;
  winRatePct: number;
  netPnlUsd: number;
  profitFactor?: number;
  anonymized: boolean;
  generatedAt: number;
};

export type ProofReceipts = {
  quantlab4Gate?: QuantLab4GateProof;
  paperJournal?: PaperJournalProof;
};

export type InstallBindings = {
  venue?: string;
  symbol?: string;
  maxSpendUsd?: number;
  dailyLossCapUsd?: number;
};

export type TaskFlowPayloadMeta = {
  venue?: string;
  symbol?: string;
  maxSpendUsd?: number;
  dailyLossCapUsd?: number;
  requires?: WorkflowBindingSlots;
  capabilities?: WorkflowCapabilities;
  forkedFrom?: ForkOrigin;
  proofReceipts?: ProofReceipts;
};

export type HubForkResult = {
  task: { id: string; name: string };
  package: HubPackage;
  forkedFrom: ForkOrigin;
};

// Only the local catalog verdict describes this version. Signed payload
// metadata and prior Paper receipts never establish replay compatibility.
export function hubReplayLabel(pkg: HubPackage, t: (key: string) => string) {
  if (pkg.kind !== "task_flow") return "";
  switch (pkg.paperReplay?.status) {
    case "ready_for_review":
      return pkg.verified === true ? t("Paper replay · Ready for review") : "";
    case "setup_required":
      return t("Paper replay · Setup required");
    case "unsupported":
      return t("Paper replay · Unsupported");
    default:
      return "";
  }
}

export function parseTaskFlowMeta(
  pkg: Pick<HubPackage, "kind" | "payload">,
): TaskFlowPayloadMeta | null {
  if (pkg.kind !== "task_flow" || !pkg.payload?.trim()) return null;
  try {
    const raw = JSON.parse(pkg.payload) as Record<string, unknown>;
    if (!raw || typeof raw !== "object") return null;
    const constraints = (raw.constraints as Record<string, unknown>) || {};
    const caps = raw.capabilities as WorkflowCapabilities | undefined;
    const reqs = raw.requires as WorkflowBindingSlots | undefined;
    const forkedFrom = raw.forkedFrom as ForkOrigin | undefined;
    const proofReceipts = raw.proofReceipts as ProofReceipts | undefined;
    return {
      venue: typeof raw.venue === "string" ? raw.venue : undefined,
      symbol: typeof raw.symbol === "string" ? raw.symbol : undefined,
      maxSpendUsd:
        typeof constraints.maxSpendUsd === "number"
          ? constraints.maxSpendUsd
          : undefined,
      dailyLossCapUsd:
        typeof constraints.dailyLossCapUsd === "number"
          ? constraints.dailyLossCapUsd
          : undefined,
      requires: reqs,
      capabilities: caps,
      forkedFrom,
      proofReceipts,
    };
  } catch {
    return null;
  }
}

export const MAX_SCRIPT_IMPORT_BYTES = 64 * 1024;

export type HubInstallPin = {
  version?: string;
  payloadSha256?: string;
  overwriteConfirm?: boolean;
  installAsCopy?: boolean;
};

export type HubInstallOptions = HubInstallPin & {
  bindings?: InstallBindings;
};

export function isLocalCollisionError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : String(err ?? "");
  return /already exists|local.*collision/i.test(msg);
}

export function installHubPackage(
  core: CoreRequester,
  id: string,
  bindingsOrOpts?: InstallBindings | HubInstallOptions,
): Promise<HubPackage> {
  const isOpts =
    Boolean(bindingsOrOpts) &&
    typeof bindingsOrOpts === "object" &&
    ("bindings" in bindingsOrOpts! ||
      "version" in bindingsOrOpts! ||
      "payloadSha256" in bindingsOrOpts! ||
      "overwriteConfirm" in bindingsOrOpts! ||
      "installAsCopy" in bindingsOrOpts!);
  const opts: HubInstallOptions = isOpts
    ? (bindingsOrOpts as HubInstallOptions)
    : { bindings: bindingsOrOpts as InstallBindings | undefined };
  const bindings = opts.bindings;
  const cleanBindings =
    bindings &&
    (bindings.venue?.trim() ||
      bindings.symbol?.trim() ||
      (bindings.maxSpendUsd && bindings.maxSpendUsd > 0) ||
      (bindings.dailyLossCapUsd && bindings.dailyLossCapUsd > 0))
      ? {
          ...(bindings.venue?.trim() ? { venue: bindings.venue.trim() } : {}),
          ...(bindings.symbol?.trim()
            ? { symbol: bindings.symbol.trim().toUpperCase() }
            : {}),
          ...(bindings.maxSpendUsd && bindings.maxSpendUsd > 0
            ? { maxSpendUsd: bindings.maxSpendUsd }
            : {}),
          ...(bindings.dailyLossCapUsd && bindings.dailyLossCapUsd > 0
            ? { dailyLossCapUsd: bindings.dailyLossCapUsd }
            : {}),
        }
      : undefined;
  return core.request<HubPackage>("hub/install", "POST", {
    id,
    ...(opts.version?.trim() ? { version: opts.version.trim() } : {}),
    ...(opts.payloadSha256?.trim()
      ? { payloadSha256: opts.payloadSha256.trim() }
      : {}),
    ...(opts.overwriteConfirm ? { overwriteConfirm: true } : {}),
    ...(opts.installAsCopy ? { installAsCopy: true } : {}),
    ...(cleanBindings ? { bindings: cleanBindings } : {}),
  });
}

export function forkHubPackage(
  core: CoreRequester,
  input: {
    packageId: string;
    name?: string;
    authorName?: string;
    version?: string;
    bindings?: InstallBindings;
  },
): Promise<HubForkResult> {
  return core.request<HubForkResult>("hub/fork", "POST", input);
}

export function exportScriptToHub(
  core: CoreRequester,
  input: {
    scriptId: string;
    authorName?: string;
    description?: string;
    version?: string;
    category?: string;
  },
): Promise<HubPackage> {
  return core.request<HubPackage>("hub/export-script", "POST", input);
}

export function exportTaskToHub(
  core: CoreRequester,
  input: {
    taskId: string;
    authorName?: string;
    description?: string;
    version?: string;
    includePaperProof?: boolean;
    proofWindowDays?: number;
    forkedFrom?: ForkOrigin;
  },
): Promise<HubPackage> {
  return core.request<HubPackage>("hub/export-task", "POST", input);
}

export function isIndicatorScript(
  script: Pick<LabScript, "category">,
): boolean {
  return (script.category || "").trim().toLowerCase() === "indicator";
}

export function isIndicatorHubPackage(
  pkg: Pick<HubPackage, "kind" | "category" | "payload">,
): boolean {
  if (pkg.kind !== "fasedscript") return false;
  if ((pkg.category || "").trim().toLowerCase() === "indicator") return true;
  return (
    /\bplot\s*\(/.test(pkg.payload) && !/\bstrategy\s*\(/.test(pkg.payload)
  );
}

export function isStrategyHubPackage(
  pkg: Pick<HubPackage, "kind" | "category" | "payload">,
): boolean {
  if (pkg.kind === "task_flow" || pkg.kind === "desk_blueprint") return true;
  if (pkg.kind === "fasedscript") {
    return !isIndicatorHubPackage(pkg);
  }
  return false;
}

export function serializeScriptBundle(script: {
  id: string;
  name: string;
  category: string;
  description?: string;
  source: string;
}): string {
  const bundle: ScriptBundleV1 = {
    schema: "fased-script/1",
    id: slugifyScriptId(script.id || script.name),
    name: script.name.trim() || "Custom Script",
    category: (script.category || "indicator").trim().toLowerCase(),
    ...(script.description?.trim()
      ? { description: script.description.trim() }
      : {}),
    source: script.source,
  };
  return JSON.stringify(bundle, null, 2);
}

export function parseScriptBundle(raw: string): {
  id: string;
  name: string;
  category: string;
  description: string;
  source: string;
} {
  const trimmed = raw.trim();
  if (!trimmed) {
    throw new Error("Script JSON bundle is empty");
  }
  if (trimmed.length > 64 * 1024) {
    throw new Error("Script JSON bundle exceeds 64 KiB limit");
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    throw new Error("Invalid JSON bundle format");
  }
  if (!parsed || typeof parsed !== "object") {
    throw new Error("Script JSON bundle must be an object");
  }
  const obj = parsed as Record<string, unknown>;
  if (obj.schema !== undefined && obj.schema !== "fased-script/1") {
    throw new Error("Unsupported script bundle schema");
  }
  const source = typeof obj.source === "string" ? obj.source : "";
  if (!source.trim()) {
    throw new Error("Script JSON bundle requires non-empty source");
  }
  const name =
    typeof obj.name === "string" && obj.name.trim()
      ? obj.name.trim().slice(0, 120)
      : "Imported Script";
  const rawId =
    typeof obj.id === "string" && obj.id.trim() ? obj.id.trim() : name;
  const category =
    typeof obj.category === "string" && obj.category.trim()
      ? obj.category.trim().toLowerCase().slice(0, 32)
      : /\bstrategy\s*\(/.test(source)
        ? "trend"
        : "indicator";
  const description =
    typeof obj.description === "string"
      ? obj.description.trim().slice(0, 240)
      : "";
  return {
    id: slugifyScriptId(rawId),
    name,
    category,
    description,
    source,
  };
}

export function buildPlotPolyline(
  values: (number | null)[],
  width: number,
  height: number,
): string {
  const valid: { idx: number; val: number }[] = [];
  let minVal = Infinity;
  let maxVal = -Infinity;
  for (let i = 0; i < values.length; i++) {
    const v = values[i];
    if (typeof v !== "number" || !Number.isFinite(v)) continue;
    valid.push({ idx: i, val: v });
    if (v < minVal) minVal = v;
    if (v > maxVal) maxVal = v;
  }
  if (valid.length === 0 || values.length === 0) return "";
  if (valid.length === 1) {
    const y = height / 2;
    return `0,${y.toFixed(1)} ${width.toFixed(1)},${y.toFixed(1)}`;
  }
  const spanX = Math.max(1, values.length - 1);
  const spanY = maxVal - minVal;
  const padY = 4;
  const usableH = Math.max(2, height - padY * 2);
  return valid
    .map(({ idx, val }) => {
      const x = (idx / spanX) * width;
      const y =
        spanY === 0 ? height / 2 : padY + ((maxVal - val) / spanY) * usableH;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
}

export function intervalToSeconds(interval: string): number {
  switch (interval.trim().toLowerCase()) {
    case "1m":
      return 60;
    case "5m":
      return 300;
    case "15m":
      return 900;
    case "30m":
      return 1800;
    case "1h":
      return 3600;
    case "4h":
      return 14400;
    case "1d":
      return 86400;
    default:
      return 900;
  }
}

export function buildStrategyTaskDraft(args: {
  scriptId: string;
  scriptName: string;
  venue: string;
  symbol: string;
  interval: string;
  description?: string;
}): TaskComposerDraftSeed {
  const cleanName = args.scriptName.trim() || args.scriptId;
  const cleanSym = args.symbol.trim().toUpperCase() || "BTC";
  const cleanVenue = args.venue.trim().toLowerCase() || "hyperliquid";
  return {
    name: `${cleanName} · ${cleanSym}`.slice(0, 64),
    goalDomain: "trading",
    goalObjective:
      args.description?.trim() ||
      `Run ${cleanName} (${args.scriptId}) on ${cleanVenue} ${cleanSym} ${args.interval} with bounded risk checks.`,
    scheduleKind: "interval",
    intervalSec: intervalToSeconds(args.interval),
    venue: cleanVenue,
    symbol: cleanSym,
    scriptId: args.scriptId,
    strategyId: args.scriptId,
    execMode: "hybrid",
    approvalPolicy: "semi_auto",
  };
}

export function hubKindLabel(kind: HubPackage["kind"]): string {
  switch ((kind || "").toLowerCase().trim()) {
    case "task_flow":
      return "Visual Flow";
    case "wen_curve":
      return "WEN Curve";
    case "fasedscript":
      return "FasedScript";
    case "watchlist_pack":
      return "Watchlist";
    case "desk_blueprint":
      return "Blueprint";
    case "skill":
      return "Skill";
    default:
      return kind;
  }
}

export function formatHubPrice(
  pkg: Pick<HubPackage, "priceMonthlyUsd" | "priceMonthlyFcod">,
): string {
  const usd = pkg.priceMonthlyUsd ?? 0;
  const fcod = pkg.priceMonthlyFcod ?? 0;
  if (usd <= 0 && fcod <= 0) return "Free";
  const parts: string[] = [];
  if (usd > 0) parts.push(`$${usd.toFixed(0)}/mo`);
  if (fcod > 0) parts.push(`${fcod.toFixed(0)} FCOD`);
  return parts.join(" · ");
}

export function downloadScriptBundle(
  script: Parameters<typeof serializeScriptBundle>[0],
) {
  const content = serializeScriptBundle(script);
  const blob = new Blob([content], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `${slugifyScriptId(script.id || script.name)}.fasedscript.json`;
  try {
    a.click();
  } finally {
    URL.revokeObjectURL(url);
  }
}
