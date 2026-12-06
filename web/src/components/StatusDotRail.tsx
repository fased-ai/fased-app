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
        const dot = (
          <i
            className={`wt-status-dot ${toneClass(item.tone)}`}
            aria-hidden="true"
          />
        );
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
