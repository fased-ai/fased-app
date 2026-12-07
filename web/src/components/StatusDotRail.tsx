import {
  Activity,
  LockKeyhole,
  Newspaper,
  Radio,
  Server,
  ShieldCheck,
  Sparkles,
  TrendingUp,
  Zap,
} from "../icons";

export type StatusDotTone = "ok" | "warn" | "danger" | "muted";

export interface StatusDotItem {
  id: string;
  label: string;
  tone: StatusDotTone;
  tooltip: string;
  alertText?: string;
  onClick?: () => void;
  ariaLabel?: string;
  className?: string;
  dataLocation?: string;
  dataStatus?: string;
}

function toneClass(tone: StatusDotTone): string {
  switch (tone) {
    case "warn":
      return "is-warn";
    case "danger":
      return "is-danger";
    case "muted":
      return "is-muted";
    default:
      return "is-ok";
  }
}

function StatusIcon({ id, tone }: { id: string; tone: StatusDotTone }) {
  const cls = `wt-status-icon ${toneClass(tone)}`;
  switch (id) {
    case "core":
      return (
        <Server size={12} strokeWidth={2} className={cls} aria-hidden="true" />
      );
    case "price-feed":
      return (
        <Activity
          size={12}
          strokeWidth={2}
          className={cls}
          aria-hidden="true"
        />
      );
    case "automation":
      return (
        <Zap size={12} strokeWidth={2} className={cls} aria-hidden="true" />
      );
    case "trading":
      return (
        <TrendingUp
          size={12}
          strokeWidth={2}
          className={cls}
          aria-hidden="true"
        />
      );
    case "signer":
      return tone === "warn" ? (
        <LockKeyhole
          size={12}
          strokeWidth={2}
          className={cls}
          aria-hidden="true"
        />
      ) : (
        <ShieldCheck
          size={12}
          strokeWidth={2}
          className={cls}
          aria-hidden="true"
        />
      );
    case "feeds":
      return (
        <Newspaper
          size={12}
          strokeWidth={2}
          className={cls}
          aria-hidden="true"
        />
      );
    case "ai":
      return (
        <Sparkles
          size={12}
          strokeWidth={2}
          className={cls}
          aria-hidden="true"
        />
      );
    case "oracle":
    default:
      return (
        <Radio size={12} strokeWidth={2} className={cls} aria-hidden="true" />
      );
  }
}

export function StatusDotRail({
  items,
  ariaLabel,
  className = "",
}: {
  items: readonly StatusDotItem[];
  ariaLabel?: string;
  className?: string;
}) {
  if (items.length === 0) return null;

  return (
    <span
      className={`wt-status-rail${className ? ` ${className}` : ""}`}
      aria-label={ariaLabel}
    >
      {items.map((item) => {
        const hasAlert = Boolean(item.alertText);
        const cls = [
          item.onClick ? "wt-status-dot-btn" : "wt-status-dot-item",
          hasAlert ? `is-alert ${toneClass(item.tone)}` : "",
          item.className ?? "",
        ]
          .filter(Boolean)
          .join(" ");
        const dot = <StatusIcon id={item.id} tone={item.tone} />;
        const label = item.ariaLabel ?? item.tooltip ?? item.label;

        if (item.onClick) {
          return (
            <button
              key={item.id}
              type="button"
              className={cls}
              title={item.tooltip}
              aria-label={label}
              data-status-id={item.id}
              data-status-tone={item.tone}
              data-location={item.dataLocation}
              data-status={item.dataStatus}
              onClick={item.onClick}
            >
              {dot}
              {hasAlert ? (
                <span className="wt-status-dot-alert">{item.alertText}</span>
              ) : null}
            </button>
          );
        }

        return (
          <span
            key={item.id}
            className={cls}
            title={item.tooltip}
            aria-label={label}
            data-status-id={item.id}
            data-status-tone={item.tone}
            data-location={item.dataLocation}
            data-status={item.dataStatus}
          >
            {dot}
            {hasAlert ? (
              <span className="wt-status-dot-alert">{item.alertText}</span>
            ) : null}
          </span>
        );
      })}
    </span>
  );
}
