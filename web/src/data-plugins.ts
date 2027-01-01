import { useState, useEffect } from "react";
import { stepUpHeaders, type CoreRequestOnly } from "./auth-passkeys";

export type PluginCategory = "exchanges" | "news" | "predictions" | "rpcs";

export function formatWsStateLabel(
  state: string | undefined,
  enabled: boolean,
  t: (key: string) => string,
): string {
  if (!enabled) return t("Off");
  if (state === "live") return "Live WS";
  if (!state) return t("Unavailable");
  if (state === "idle") return "REST";
  if (state === "subscribed" || state === "synchronizing") return t("Syncing");
  if (state === "gap") return t("Data gap");
  return t(state[0].toUpperCase() + state.slice(1));
}

export interface VenueTelemetry {
  venue: string;
  requestsToday: number;
  errorsToday: number;
  rateLimitsToday: number;
  geoBlocked?: boolean;
  lastHttpStatus?: number;
  avgLatencyMs?: number;
  lastLatencyMs?: number;
  lastSuccessAt?: number;
  lastErrorAt?: number;
  lastError?: string;
  wsReconnects?: number;
  observedAtMs?: number;
  weightToday?: number;
  wsStreams?: Record<
    string,
    {
      state: string;
      lastEventMs?: number;
      reconnects?: number;
      missingFrom?: number;
    }
  >;
  wsState?: string;
  wsSymbols?: number;
  wsConsumers?: number;
  chartHits?: number;
  chartReads?: number;
  minuteUsed?: number;
  minuteLimit?: number;
  cooldownSec?: number;
  dayUtc?: string;
}

export function healthMetrics(tel?: VenueTelemetry) {
  const streams = Object.values(tel?.wsStreams ?? {});
  const now = tel?.observedAtMs ?? 0;
  const age =
    streams.length &&
    streams.every((s) => s.lastEventMs && s.lastEventMs <= now)
      ? now - Math.min(...streams.map((s) => s.lastEventMs!))
      : null;
  return {
    "Streams / consumers":
      tel?.wsConsumers != null
        ? (tel.wsSymbols ?? 0) + " / " + tel.wsConsumers
        : "—",
    "Chart cache": tel?.chartReads
      ? Math.round(((tel.chartHits ?? 0) * 100) / tel.chartReads) + "%"
      : "—",
    "Peak minute": tel?.minuteLimit
      ? (tel.minuteUsed ?? 0) + " / " + tel.minuteLimit
      : "—",
    Requests: tel?.requestsToday ?? "—",
    Weight: tel?.weightToday ?? "—",
    "Errors / Limits": tel
      ? `${tel.errorsToday} / ${tel.rateLimitsToday}`
      : "—",
    "Avg Latency": tel?.avgLatencyMs ? tel.avgLatencyMs + "ms" : "—",
    "Oldest event":
      age === null
        ? "—"
        : age < 1000
          ? age + "ms"
          : Math.floor(age / 1000) + "s",
    Gaps: tel
      ? streams.filter((s) => s.missingFrom || s.state === "gap").length
      : "—",
    Reconnects: tel?.wsReconnects ?? "—",
    Cooldown: tel?.cooldownSec ? tel.cooldownSec + "s" : "—",
  };
}

export async function refreshSocketHealth(
  core: CoreRequestOnly,
  signal: AbortSignal,
) {
  try {
    const { venues } = await core.request<{
      venues: Record<string, VenueTelemetry>;
    }>("market/telemetry", "GET", undefined, signal);
    return venues ?? null;
  } catch {
    return null;
  }
}

export interface DataPluginView {
  id: string;
  name: string;
  category: PluginCategory | string;
  kind?: string;
  region?: string;
  cluster?: string;
  endpoint?: string;
  enabled: boolean;
  dataFeedEnabled: boolean;
  tradingEnabled: boolean;
  userDisabled?: boolean;
  supportsFeed: boolean;
  supportsTrading: boolean;
  defaultChart?: boolean;
  builtIn: boolean;
  custom?: boolean;
  allowLocalhost?: boolean;
  hasApiKey: boolean;
  hasApiSecret: boolean;
  maskedApiKey?: string;
  lastCheckedAt?: number;
  lastStatus?: string;
  lastLatencyMs?: number;
  lastError?: string;
  telemetry?: VenueTelemetry;
}

export interface DataPluginsSummary {
  activeTotal: number;
  activeExchanges: number;
  activeNews: number;
  activePredictions: number;
  activeRpcs: number;
}

export interface DataPluginsResponse {
  plugins: DataPluginView[];
  summary: DataPluginsSummary;
}

export interface DataPluginPatch {
  enabled?: boolean;
  dataFeedEnabled?: boolean;
  tradingEnabled?: boolean;
  defaultChart?: boolean;
  endpoint?: string;
  apiKey?: string;
  apiSecret?: string;
  allowLocalhost?: boolean;
}

export interface CustomDataPluginInput {
  name: string;
  category: PluginCategory;
  kind?: string;
  region?: string;
  cluster?: string;
  endpoint: string;
  enabled?: boolean;
  allowLocalhost?: boolean;
  apiKey?: string;
}

export const DATA_PLUGINS_CHANGED_EVENT = "fased-data-plugins-changed";

export function notifyDataPluginsChanged() {
  if (typeof window !== "undefined") {
    window.dispatchEvent(new Event(DATA_PLUGINS_CHANGED_EVENT));
  }
}

export async function fetchDataPlugins(
  core: CoreRequestOnly,
  signal?: AbortSignal,
): Promise<DataPluginsResponse> {
  return signal
    ? core.request<DataPluginsResponse>(
        "data-plugins",
        "GET",
        undefined,
        signal,
      )
    : core.request<DataPluginsResponse>("data-plugins");
}

export async function updateDataPlugin(
  core: CoreRequestOnly,
  id: string,
  patch: DataPluginPatch,
  stepUpToken?: string,
): Promise<DataPluginView> {
  const updated = await core.request<DataPluginView>(
    `data-plugins/${encodeURIComponent(id)}`,
    "PUT",
    patch,
    undefined,
    stepUpHeaders(stepUpToken),
  );
  notifyDataPluginsChanged();
  return updated;
}

export async function addCustomDataPlugin(
  core: CoreRequestOnly,
  input: CustomDataPluginInput,
): Promise<DataPluginView> {
  const created = await core.request<DataPluginView>(
    "data-plugins/custom",
    "POST",
    input,
  );
  notifyDataPluginsChanged();
  return created;
}

export async function deleteCustomDataPlugin(
  core: CoreRequestOnly,
  id: string,
): Promise<void> {
  await core.request(`data-plugins/custom/${encodeURIComponent(id)}`, "DELETE");
  notifyDataPluginsChanged();
}

export async function testDataPlugin(
  core: CoreRequestOnly,
  id: string,
): Promise<DataPluginView> {
  return core.request<DataPluginView>(
    `data-plugins/${encodeURIComponent(id)}/test`,
    "POST",
    {},
  );
}

export function useMarketHealth(
  core: CoreRequestOnly & { mode: string },
  enabled: boolean,
) {
  const [health, setHealth] = useState<Record<string, VenueTelemetry> | null>();
  useEffect(() => {
    if (!enabled || core.mode !== "ready") {
      setHealth(undefined);
      return;
    }
    const ac = new AbortController();
    let waiting = false;
    const update = async () => {
      if (document.hidden || waiting) return;
      waiting = true;
      const next = await refreshSocketHealth(core, ac.signal);
      waiting = false;
      if (!ac.signal.aborted) setHealth(next);
    };
    void update();
    const timer = window.setInterval(update, 3000);
    document.addEventListener("visibilitychange", update);
    return () => {
      ac.abort();
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", update);
    };
  }, [enabled, core.mode, core.request]);
  return health;
}

export function feedVenue(hash: string) {
  const [route, query] = hash.split("?");
  if (route !== "#data/exchanges") return "";
  const id = new URLSearchParams(query).get("venue");
  return id === "lighter" || id === "hyperliquid" ? id : "";
}

export function streamWarning(
  tel: VenueTelemetry | undefined,
  venue: string,
  symbol: string,
) {
  const key = venue + ":" + symbol.trim();
  const item =
    tel?.wsStreams?.[key] ??
    tel?.wsStreams?.[key.replace(/-(PERP|USDC|USD)$/i, "")];
  if (!item) return "";
  if (item.missingFrom || item.state === "gap") return "Data gap";
  if (item.state === "reconnecting" || item.state === "disconnected")
    return "Disconnected";
  if (item.state !== "stale") return "";
  const age =
    item.lastEventMs && tel?.observedAtMs
      ? Math.floor((tel.observedAtMs - item.lastEventMs) / 1000)
      : -1;
  return age < 0
    ? "Stale"
    : "Stale · " + (age >= 60 ? Math.floor(age / 60) + "m" : age + "s");
}
