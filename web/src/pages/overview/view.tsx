import { lazy } from "react";
import { type UniversalTask } from "../../tasks";
export const LazyTradeBridgeProvider = lazy(() =>
  import("../../components/news/NewsTradeBridgePane").then((m) => ({
    default: m.NewsTradeBridgeProvider,
  })),
);

export const LazyTradeBridgePane = lazy(() =>
  import("../../components/news/NewsTradeBridgePane").then((m) => ({
    default: m.NewsTradeBridgePane,
  })),
);

export const LazyNewsBridgePane = lazy(() =>
  import("../../components/trade/TradeNewsBridgePane").then((m) => ({
    default: m.TradeNewsBridgePane,
  })),
);

export const LazyMineBridgeProvider = lazy(() =>
  import("../../components/overview/OverviewMineBridgePane").then((m) => ({
    default: m.OverviewMineBridgeProvider,
  })),
);

export const LazyMineBridgePane = lazy(() =>
  import("../../components/overview/OverviewMineBridgePane").then((m) => ({
    default: m.OverviewMineBridgePane,
  })),
);

export const ROLE_LABELS: Record<string, string> = {
  mining: "Mining",
  trading: "Trading",
  vault: "Vault",
  agent: "Agent",
  watch: "Watch",
};

export const DOMAIN_LABELS: Record<string, string> = {
  mining: "Mining",
  trading: "Trading",
  news: "News",
  notifications: "Alerts",
  portfolio: "Portfolio",
  research: "Research",
  monitoring: "Monitoring",
  custom: "Custom",
};

export function shortAddress(pubkey: string): string {
  if (!pubkey || pubkey.length <= 12) return pubkey;
  return `${pubkey.slice(0, 6)}…${pubkey.slice(-4)}`;
}

export function formatSol(value: number): string {
  if (!Number.isFinite(value) || value === 0) return "0 SOL";
  const rounded =
    value >= 100
      ? value.toFixed(2)
      : value >= 1
        ? value.toFixed(3)
        : value.toFixed(4);
  return `${Number.parseFloat(rounded)} SOL`;
}

export function formatUsdPrice(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return "—";
  return `$${value.toLocaleString(undefined, { maximumFractionDigits: 0 })}`;
}

export function formatCountdown(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${m}:${String(rem).padStart(2, "0")}`;
}

export function formatCronExpr(expr: string): string {
  const parts = expr.trim().split(/\s+/);
  if (parts.length !== 5) return expr;
  const [min, hour, dom, mon, dow] = parts;
  if (
    min.startsWith("*/") &&
    hour === "*" &&
    dom === "*" &&
    mon === "*" &&
    dow === "*"
  ) {
    return `Every ${min.slice(2)}m`;
  }
  const mm = Number.parseInt(min, 10);
  const hh = Number.parseInt(hour, 10);
  if (
    Number.isFinite(mm) &&
    Number.isFinite(hh) &&
    dom === "*" &&
    mon === "*"
  ) {
    const time = `${String(hh).padStart(2, "0")}:${String(mm).padStart(2, "0")}`;
    if (dow === "*") return `Daily ${time}`;
    if (dow === "1-5") return `Weekdays ${time}`;
  }
  return expr;
}

export function formatTaskCadence(task: UniversalTask): string {
  if (task.scheduleKind === "continuous") return "Continuous";
  if (task.scheduleKind === "event") return "On signal";
  if (task.scheduleKind === "once") return "Once";
  if (task.scheduleKind === "interval" && task.scheduleSpec.intervalSec) {
    const sec = task.scheduleSpec.intervalSec;
    if (sec >= 3600 && sec % 3600 === 0) return `Every ${sec / 3600}h`;
    if (sec >= 60 && sec % 60 === 0) return `Every ${sec / 60}m`;
    return `Every ${sec}s`;
  }
  if (task.scheduleKind === "cron" && task.scheduleSpec.cronExpr) {
    return formatCronExpr(task.scheduleSpec.cronExpr);
  }
  return "Scheduled";
}

export function formatAge(tsSeconds: number): string {
  if (!tsSeconds) return "";
  const diff = Math.max(0, Math.floor(Date.now() / 1000 - tsSeconds));
  if (diff < 60) return `${diff}s`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  return `${Math.floor(diff / 86400)}d`;
}
