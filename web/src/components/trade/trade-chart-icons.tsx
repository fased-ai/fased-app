export type TradeChartIconKind =
  | "candles"
  | "hollow"
  | "bars"
  | "line"
  | "area"
  | "renko"
  | "footprint"
  | "technicals"
  | "fx";

export function TradeChartIcon({
  kind,
  size = 14,
}: {
  kind: TradeChartIconKind;
  size?: number;
}) {
  const shared = {
    width: size,
    height: size,
    viewBox: "0 0 16 16",
    fill: "none",
    stroke: "currentColor",
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    className: "trd-chart-ico",
    "aria-hidden": true as const,
  };

  if (kind === "hollow") {
    return (
      <svg {...shared} strokeWidth="1.4">
        <path d="M5 2.5v2M5 10.5v3M11 3.5v2M11 11.5v2" />
        <rect x="3.5" y="4.5" width="3" height="6" rx="0.5" />
        <rect
          x="9.5"
          y="5.5"
          width="3"
          height="6"
          rx="0.5"
          fill="currentColor"
        />
      </svg>
    );
  }
  if (kind === "bars") {
    return (
      <svg {...shared} strokeWidth="1.4">
        <path d="M5 3v10M3.2 6H5M5 10h1.8M11 2.5v11M9.2 9.5H11M11 5.5h1.8" />
      </svg>
    );
  }
  if (kind === "line") {
    return (
      <svg {...shared} strokeWidth="1.6">
        <path d="M2 11.5l3.5-4 3 2.5L14 4" />
      </svg>
    );
  }
  if (kind === "area") {
    return (
      <svg {...shared} strokeWidth="1.5">
        <path
          d="M2 11.5l3.5-4 3 2.5L14 4v9H2z"
          fill="currentColor"
          fillOpacity="0.18"
          stroke="none"
        />
        <path d="M2 11.5l3.5-4 3 2.5L14 4" />
      </svg>
    );
  }
  if (kind === "renko") {
    return (
      <svg {...shared} strokeWidth="1.2">
        <rect
          x="2.2"
          y="9.2"
          width="3.6"
          height="3.6"
          rx="0.5"
          fill="var(--wt-danger)"
          stroke="none"
        />
        <rect
          x="6.2"
          y="5.6"
          width="3.6"
          height="3.6"
          rx="0.5"
          fill="var(--wt-ok)"
          stroke="none"
        />
        <rect
          x="10.2"
          y="2.2"
          width="3.6"
          height="3.6"
          rx="0.5"
          fill="var(--wt-cyan)"
          stroke="none"
        />
      </svg>
    );
  }
  if (kind === "footprint") {
    return (
      <svg {...shared} strokeWidth="1.3">
        <rect x="2.2" y="2.5" width="4.8" height="3" rx="0.5" />
        <rect
          x="9"
          y="2.5"
          width="4.8"
          height="3"
          rx="0.5"
          fill="currentColor"
          fillOpacity="0.35"
        />
        <rect
          x="2.2"
          y="6.5"
          width="4.8"
          height="3"
          rx="0.5"
          fill="currentColor"
          fillOpacity="0.35"
        />
        <rect x="9" y="6.5" width="4.8" height="3" rx="0.5" />
        <rect x="2.2" y="10.5" width="4.8" height="3" rx="0.5" />
        <rect x="9" y="10.5" width="4.8" height="3" rx="0.5" />
      </svg>
    );
  }
  if (kind === "technicals") {
    return (
      <svg {...shared} strokeWidth="1.5">
        <path d="M2.5 11.5a5.5 5.5 0 0 1 11 0" />
        <path d="M8 11.5L10.8 7" />
        <circle cx="8" cy="11.5" r="1.1" fill="currentColor" stroke="none" />
      </svg>
    );
  }
  if (kind === "fx") {
    return (
      <svg {...shared} strokeWidth="1.5">
        <path d="M2.5 11.5L6 7.5l3 2.5 4.5-5.5" />
        <path d="M10.5 4.5h3v3" />
      </svg>
    );
  }
  return (
    <svg {...shared} strokeWidth="1.4">
      <path d="M5 2v2.5M5 10.5V14M11 3v2M11 11v3" />
      <rect x="3.5" y="4.5" width="3" height="6" rx="0.5" fill="currentColor" />
      <rect x="9.5" y="5.5" width="3" height="6" rx="0.5" />
    </svg>
  );
}
