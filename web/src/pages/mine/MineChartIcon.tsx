import type { ChartStyleMode } from "./MineMarketChart";
export function ChartIcon({
  kind,
}: {
  kind: "fx" | "reset" | "expand" | "collapse" | ChartStyleMode;
}) {
  if (kind === "expand") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M9.5 2.5h4v4M13.5 2.5L9 7M6.5 13.5h-4v-4M2.5 13.5L7 9" />
      </svg>
    );
  }
  if (kind === "collapse") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M9 7h4V3M13.5 2.5L9 7M7 9H3v4M2.5 13.5L7 9" />
      </svg>
    );
  }
  if (kind === "fx") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M2.5 11.5L6 7.5l3 2.5 4.5-5.5" />
        <path d="M10.5 4.5h3v3" />
      </svg>
    );
  }
  if (kind === "reset") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M3 8a5 5 0 1 1 1.4 3.5" />
        <path d="M3 4.5V8h3.5" />
      </svg>
    );
  }
  if (kind === "line") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M2 11.5l3.5-4 3 2.5L14 4" />
      </svg>
    );
  }
  if (kind === "baseline") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <line
          x1="2"
          y1="8.5"
          x2="14"
          y2="8.5"
          stroke="currentColor"
          strokeDasharray="2 2"
          opacity="0.65"
        />
        <path d="M2 11l3-4 2.5 2L11 4.5 14 7" stroke="#2FB88C" />
      </svg>
    );
  }
  if (kind === "bars") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M5 3v10M3.2 6H5M5 10h1.8M11 2.5v11M9.2 9.5H11M11 5.5h1.8" />
      </svg>
    );
  }
  if (kind === "renko") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        strokeWidth="1.2"
        aria-hidden="true"
      >
        <rect x="2" y="9" width="3.5" height="3.5" rx="0.5" fill="#E0566F" />
        <rect x="6" y="6" width="3.5" height="3.5" rx="0.5" fill="#2FB88C" />
        <rect x="10" y="3" width="3.5" height="3.5" rx="0.5" fill="#33A9B8" />
      </svg>
    );
  }
  if (kind === "pulse") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M3 13V9M6.3 13V5.5M9.7 13V3.5M13 13V7.5" />
      </svg>
    );
  }
  if (kind === "technicals") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <path d="M2.5 11.5a5.5 5.5 0 0 1 11 0" />
        <path d="M8 11.5L10.8 7" />
        <circle cx="8" cy="11.5" r="1.1" fill="currentColor" stroke="none" />
      </svg>
    );
  }
  if (kind === "hollow") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        aria-hidden="true"
      >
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
  if (kind === "rounds") {
    return (
      <svg
        className="rmc-ico"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <rect
          x="2.5"
          y="4"
          width="3"
          height="8"
          rx="0.7"
          fill="#E0566F"
          stroke="#E0566F"
        />
        <rect
          x="6.5"
          y="6"
          width="3"
          height="5"
          rx="0.7"
          fill="#6F7889"
          stroke="#6F7889"
        />
        <rect
          x="10.5"
          y="3"
          width="3"
          height="9"
          rx="0.7"
          fill="#2FB88C"
          stroke="#2FB88C"
        />
      </svg>
    );
  }
  return (
    <svg
      className="rmc-ico"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M5 2v2.5M5 10.5V14M11 3v2M11 11v3" />
      <rect x="3.5" y="4.5" width="3" height="6" rx="0.5" fill="currentColor" />
      <rect
        x="9.5"
        y="5.5"
        width="3"
        height="6"
        rx="0.5"
        fill={kind === "ha" ? "#2FB88C" : "none"}
      />
    </svg>
  );
}
