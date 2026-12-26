import type {
  EngineNotificationPref,
  NotificationItem,
  NotificationPreferences,
  NotificationSource,
  NotificationStyle,
} from "./automation";
import type { ActionIconKind, TradingSoundKind } from "./notifications-audio";

export type NotificationTone = "success" | "info" | "warn" | "error";

export type OverlayNotificationItem = {
  approvalId?: string;
  id: string;
  source: NotificationSource;
  style: Exclude<NotificationStyle, "inbox" | "off">;
  tone: NotificationTone;
  category?: string;
  icon?: ActionIconKind;
  title: string;
  detail?: string;
  ticker?: string;
  txSignature?: string;
  roundSlot?: number;
  actionLabel?: string;
  actionRoute?: string;
  onAction?: () => void;
  durationMs: number;
  persistent: boolean;
  dedupeKey?: string;
};

export type PushNotificationInput = {
  approvalId?: string;
  id?: string;
  source: NotificationSource;
  category?: string;
  kind?: string;
  eventKey?: string;
  tone?: NotificationTone;
  severity?: "info" | "warn" | "critical";
  icon?: ActionIconKind;
  title: string;
  detail?: string;
  ticker?: string;
  venue?: string;
  txSignature?: string;
  roundSlot?: number;
  actionLabel?: string;
  actionRoute?: string;
  onAction?: () => void;
  durationMs?: number;
  sound?: TradingSoundKind;
  urgency?: number;
  dedupeKey?: string;
  record?: boolean;
  styleOverride?: NotificationStyle;
};

export const NOTIFICATION_SOURCES: NotificationSource[] = [
  "mine",
  "trade",
  "tasks",
  "news",
  "chat",
  "wallets",
  "system",
];

export type EngineCatalogMeta = {
  id: NotificationSource;
  label: string;
  events: { key: string; label: string }[];
};

export const ENGINE_NOTIFICATION_CATALOG: EngineCatalogMeta[] = [
  {
    id: "mine",
    label: "Mine",
    events: [
      { key: "fills", label: "Round commits" },
      { key: "wins", label: "Wins & settlements" },
      { key: "reveal", label: "Reveal window alerts" },
      { key: "keeper", label: "Self-Keeper & claims" },
      { key: "sessions", label: "Session lifecycle" },
      { key: "oracle", label: "Oracle & volatility" },
    ],
  },
  {
    id: "trade",
    label: "Trade",
    events: [
      { key: "fills", label: "Orders & fills" },
      { key: "stops", label: "Stops & targets" },
      { key: "cancels", label: "Cancels" },
      { key: "rejections", label: "Rejections" },
      { key: "liquidations", label: "Liquidations" },
      { key: "approvals", label: "Approvals" },
      { key: "triggers", label: "Price & script alerts" },
    ],
  },
  {
    id: "tasks",
    label: "Tasks",
    events: [
      { key: "runs", label: "Routine completions" },
      { key: "failures", label: "Task failures" },
      { key: "approvals", label: "Action approvals" },
      { key: "kill_switch", label: "Kill switch alerts" },
    ],
  },
  {
    id: "news",
    label: "News",
    events: [
      { key: "breaking", label: "Breaking headlines" },
      { key: "watchlist", label: "Watchlist catalysts" },
      { key: "predictions", label: "Prediction spreads" },
    ],
  },
  {
    id: "chat",
    label: "Chat",
    events: [
      { key: "completed", label: "Completed runs" },
      { key: "approvals", label: "Tool approvals" },
      { key: "errors", label: "Provider & quota errors" },
    ],
  },
  {
    id: "wallets",
    label: "Wallets",
    events: [
      { key: "transfers", label: "Sends & receipts" },
      { key: "signer", label: "Signer status" },
      { key: "caps", label: "Auto-spend limits" },
      { key: "rpc", label: "Solana RPC health" },
    ],
  },
  {
    id: "system",
    label: "System",
    events: [
      { key: "updates", label: "App updates" },
      { key: "connection", label: "Connection status" },
      { key: "health", label: "Instance health" },
    ],
  },
];

export const DEFAULT_NOTIFICATION_PREFERENCES: NotificationPreferences = {
  dnd: false,
  soundMode: "important",
  maxVisibleToasts: 4,
  dismissPreset: "normal",
  osPushOnlyWhenHidden: true,
  engines: {
    mine: {
      enabled: true,
      style: "toast",
      channels: {
        inApp: true,
        sound: true,
        osPush: true,
        telegram: true,
        webhook: false,
      },
      events: {
        fills: true,
        wins: true,
        reveal: true,
        keeper: true,
        sessions: true,
        oracle: true,
      },
    },
    trade: {
      enabled: true,
      style: "toast",
      channels: {
        inApp: true,
        sound: true,
        osPush: true,
        telegram: true,
        webhook: true,
      },
      events: {
        fills: true,
        stops: true,
        cancels: true,
        rejections: true,
        liquidations: true,
        approvals: true,
        triggers: true,
      },
    },
    news: {
      enabled: true,
      style: "ticker",
      minUrgency: 0.75,
      channels: {
        inApp: true,
        sound: false,
        osPush: false,
        telegram: false,
        webhook: false,
      },
      events: {
        breaking: true,
        watchlist: true,
        predictions: false,
      },
    },
    tasks: {
      enabled: true,
      style: "pill",
      channels: {
        inApp: true,
        sound: false,
        osPush: true,
        telegram: true,
        webhook: true,
      },
      events: {
        runs: false,
        failures: true,
        approvals: true,
        kill_switch: true,
      },
    },
    chat: {
      enabled: true,
      style: "pill",
      channels: {
        inApp: true,
        sound: false,
        osPush: true,
        telegram: false,
        webhook: false,
      },
      events: {
        completed: true,
        approvals: true,
        errors: true,
      },
    },
    wallets: {
      enabled: true,
      style: "toast",
      channels: {
        inApp: true,
        sound: true,
        osPush: true,
        telegram: true,
        webhook: false,
      },
      events: {
        transfers: true,
        signer: true,
        caps: true,
        rpc: true,
      },
    },
    system: {
      enabled: true,
      style: "pill",
      channels: {
        inApp: true,
        sound: false,
        osPush: false,
        telegram: false,
        webhook: false,
      },
      events: {
        updates: true,
        connection: true,
        health: true,
      },
    },
  },
};

const NOTIFICATION_PREFS_STORAGE_KEY = "fased.notification-prefs.v1";

export function normalizeNotificationPreferences(
  input?: Partial<NotificationPreferences> | null,
): NotificationPreferences {
  const def = DEFAULT_NOTIFICATION_PREFERENCES;
  if (!input) {
    return structuredClone(def);
  }
  const soundMode =
    input.soundMode === "all" ||
    input.soundMode === "important" ||
    input.soundMode === "muted"
      ? input.soundMode
      : def.soundMode;
  const maxVisibleToasts =
    typeof input.maxVisibleToasts === "number" &&
    Number.isFinite(input.maxVisibleToasts)
      ? Math.min(4, Math.max(2, Math.round(input.maxVisibleToasts)))
      : def.maxVisibleToasts;
  const dismissPreset =
    input.dismissPreset === "short" ||
    input.dismissPreset === "normal" ||
    input.dismissPreset === "long"
      ? input.dismissPreset
      : def.dismissPreset;

  const engines = {} as Record<NotificationSource, EngineNotificationPref>;
  for (const src of NOTIFICATION_SOURCES) {
    const defEng = def.engines[src];
    const raw = input.engines?.[src];
    const style =
      raw?.style === "toast" ||
      raw?.style === "ticker" ||
      raw?.style === "pill" ||
      raw?.style === "action_card" ||
      raw?.style === "banner" ||
      raw?.style === "inbox" ||
      raw?.style === "off"
        ? raw.style
        : defEng.style;
    engines[src] = {
      enabled: typeof raw?.enabled === "boolean" ? raw.enabled : defEng.enabled,
      style,
      channels: {
        inApp:
          typeof raw?.channels?.inApp === "boolean"
            ? raw.channels.inApp
            : defEng.channels.inApp,
        sound:
          typeof raw?.channels?.sound === "boolean"
            ? raw.channels.sound
            : defEng.channels.sound,
        osPush:
          typeof raw?.channels?.osPush === "boolean"
            ? raw.channels.osPush
            : defEng.channels.osPush,
        telegram:
          typeof raw?.channels?.telegram === "boolean"
            ? raw.channels.telegram
            : defEng.channels.telegram,
        webhook:
          typeof raw?.channels?.webhook === "boolean"
            ? raw.channels.webhook
            : defEng.channels.webhook,
      },
      minUrgency:
        typeof raw?.minUrgency === "number" && Number.isFinite(raw.minUrgency)
          ? Math.min(1, Math.max(0, raw.minUrgency))
          : defEng.minUrgency,
      events: { ...defEng.events, ...(raw?.events ?? {}) },
    };
  }

  return {
    dnd: typeof input.dnd === "boolean" ? input.dnd : def.dnd,
    soundMode,
    maxVisibleToasts,
    dismissPreset,
    osPushOnlyWhenHidden:
      typeof input.osPushOnlyWhenHidden === "boolean"
        ? input.osPushOnlyWhenHidden
        : def.osPushOnlyWhenHidden,
    engines,
  };
}

export function loadCachedNotificationPreferences(): NotificationPreferences {
  try {
    if (typeof localStorage === "undefined") {
      return structuredClone(DEFAULT_NOTIFICATION_PREFERENCES);
    }
    const raw = localStorage.getItem(NOTIFICATION_PREFS_STORAGE_KEY);
    if (!raw) return structuredClone(DEFAULT_NOTIFICATION_PREFERENCES);
    return normalizeNotificationPreferences(
      JSON.parse(raw) as Partial<NotificationPreferences>,
    );
  } catch {
    return structuredClone(DEFAULT_NOTIFICATION_PREFERENCES);
  }
}

export function saveCachedNotificationPreferences(
  prefs: NotificationPreferences,
): void {
  try {
    if (typeof localStorage === "undefined") return;
    localStorage.setItem(NOTIFICATION_PREFS_STORAGE_KEY, JSON.stringify(prefs));
  } catch {
    // Ignore private mode / storage quota issues
  }
}

export function resolveNotificationSource(
  source?: string | null,
  kind?: string | null,
): NotificationSource {
  const cleanSource = String(source ?? "")
    .trim()
    .toLowerCase();
  if (NOTIFICATION_SOURCES.includes(cleanSource as NotificationSource)) {
    return cleanSource as NotificationSource;
  }
  const cleanKind = String(kind ?? "")
    .trim()
    .toLowerCase();
  if (
    cleanKind.startsWith("mine") ||
    cleanKind === "mining" ||
    cleanKind === "wen_mining"
  ) {
    return "mine";
  }
  if (
    cleanKind === "trade" ||
    cleanKind === "desk" ||
    cleanKind === "price" ||
    cleanKind === "indicator" ||
    cleanKind === "drawing_breach" ||
    cleanKind === "fasedscript"
  ) {
    return "trade";
  }
  if (cleanKind === "news" || cleanKind === "prediction") {
    return "news";
  }
  if (
    cleanKind === "task" ||
    cleanKind === "tasks" ||
    cleanKind === "cron" ||
    cleanKind === "kill_switch" ||
    cleanKind === "approval"
  ) {
    return "tasks";
  }
  if (
    cleanKind.startsWith("wallet") ||
    cleanKind.startsWith("custody") ||
    cleanKind === "signer"
  ) {
    return "wallets";
  }
  if (cleanKind === "chat" || cleanKind === "agent") {
    return "chat";
  }
  return "system";
}

export function resolveNotificationTone(
  tone?: string | null,
  severity?: string | null,
): NotificationTone {
  const t = String(tone ?? "")
    .trim()
    .toLowerCase();
  if (t === "success" || t === "info" || t === "warn" || t === "error") {
    return t;
  }
  const s = String(severity ?? "")
    .trim()
    .toLowerCase();
  if (s === "critical") return "error";
  if (s === "warn") return "warn";
  return "info";
}

export function resolveEffectiveNotificationStyle(
  input: Pick<
    PushNotificationInput,
    | "source"
    | "category"
    | "kind"
    | "tone"
    | "severity"
    | "styleOverride"
    | "eventKey"
  >,
  enginePref: EngineNotificationPref,
): NotificationStyle {
  if (input.styleOverride === "toast") {
    return "toast";
  }
  const baseStyle = input.styleOverride ?? enginePref.style;
  if (baseStyle === "off" || baseStyle === "inbox") {
    return baseStyle;
  }
  if (
    input.category === "approval" ||
    input.kind === "kill_switch" ||
    input.eventKey === "approvals" ||
    input.eventKey === "kill_switch" ||
    input.eventKey === "failures"
  ) {
    return "action_card";
  }
  if (
    (input.source === "wallets" || input.source === "system") &&
    (input.severity === "critical" ||
      (input.tone === "error" &&
        (input.eventKey === "signer" ||
          input.eventKey === "connection" ||
          input.eventKey === "rpc")))
  ) {
    return "banner";
  }
  return baseStyle;
}

export function resolveDismissDurationMs(
  preset: NotificationPreferences["dismissPreset"],
  tone: NotificationTone,
  style: Exclude<NotificationStyle, "inbox" | "off">,
  explicitMs?: number,
): number {
  if (style === "action_card" || style === "banner") {
    return 0;
  }
  if (typeof explicitMs === "number" && explicitMs > 0) {
    return explicitMs;
  }
  const mult = preset === "short" ? 0.65 : preset === "long" ? 1.45 : 1;
  if (style === "ticker") return Math.round(7000 * mult);
  if (style === "pill") return Math.round(4500 * mult);
  const base = tone === "error" || tone === "warn" ? 12000 : 8000;
  return Math.round(base * mult);
}

function inferSoundForNotification(
  n: NotificationItem,
  tone: "success" | "info" | "warn" | "error",
  severity: "info" | "warn" | "critical",
): TradingSoundKind {
  const explicit = (n.sound || "").trim().toLowerCase();
  if (
    explicit === "fill" ||
    explicit === "live" ||
    explicit === "closing" ||
    explicit === "win" ||
    explicit === "sweep" ||
    explicit === "reveal" ||
    explicit === "error"
  ) {
    return explicit;
  }
  const kind = (n.kind || "").toLowerCase();
  const cat = (n.category || "").toLowerCase();
  if (
    severity === "critical" ||
    tone === "error" ||
    kind === "kill_switch" ||
    cat === "liquidation" ||
    cat === "reject"
  ) {
    return "error";
  }
  if (
    kind === "price" ||
    kind === "drawing_breach" ||
    kind === "indicator" ||
    kind === "fasedscript" ||
    cat === "trigger"
  ) {
    return "reveal";
  }
  if (kind === "approval" || cat === "approval") {
    return "closing";
  }
  if (tone === "success" && cat === "win") {
    return "win";
  }
  return "fill";
}

function approvalId(n: NotificationItem) {
  if (n.category !== "approval" || !n.metadataJson || n.untrusted) return;
  try {
    const id = JSON.parse(n.metadataJson)?.approvalId;
    if (typeof id === "string" && id) return id;
  } catch {
    // Unmatched alerts remain visible until dismissed.
  }
}

export function serverNotificationToPush(
  n: NotificationItem,
): PushNotificationInput {
  const source = resolveNotificationSource(n.source, n.kind);
  const tone = resolveNotificationTone(n.tone, n.severity);
  const severity: "info" | "warn" | "critical" =
    n.severity === "critical" || n.severity === "warn" ? n.severity : "info";
  return {
    id: n.id,
    approvalId: approvalId(n),
    source,
    category: n.category,
    kind: n.kind,
    eventKey: n.eventKey,
    tone,
    severity,
    title: n.title,
    detail: n.body || undefined,
    ticker: n.ticker || undefined,
    venue: n.venue || undefined,
    txSignature: n.txSignature || undefined,
    actionLabel: n.actionLabel || undefined,
    actionRoute: n.actionRoute || undefined,
    sound: inferSoundForNotification(n, tone, severity),
    urgency: n.urgency,
    dedupeKey: n.dedupeKey || n.id,
    record: false,
  };
}

export function notificationSourceLabel(source: NotificationSource): string {
  switch (source) {
    case "mine":
      return "Mine";
    case "trade":
      return "Trade";
    case "tasks":
      return "Tasks";
    case "news":
      return "News";
    case "chat":
      return "Chat";
    case "wallets":
      return "Wallets";
    case "system":
      return "System";
  }
}
