import {
  formatCatalystLabel,
  formatProbPct,
  formatSignedDeltaPct,
  type IntelEvent,
  type MatchedPredictionMarket,
  type PredictionMarket,
  type TapeTickerPulse,
} from "../../news";

export interface StoryImpactGraphProps {
  t: (key: string) => string;
  event: IntelEvent;
  matchedMarkets?: MatchedPredictionMarket[];
  marketTape?: TapeTickerPulse[];
  onOpenTickerChart: (symbol: string, sentiment?: string) => void;
  onTradeMarket?: (market: PredictionMarket) => void;
  onCreateAlertFromEvent: (ev: IntelEvent) => void;
}

function truncateText(value: string, max: number): string {
  const clean = value.trim();
  if (clean.length <= max) return clean;
  return `${clean.slice(0, Math.max(1, max - 1))}…`;
}

export function StoryImpactGraph({
  t,
  event,
  matchedMarkets = [],
  marketTape = [],
  onOpenTickerChart,
  onTradeMarket,
  onCreateAlertFromEvent,
}: StoryImpactGraphProps) {
  const toneClass =
    event.sentiment === "bullish"
      ? "is-bull"
      : event.sentiment === "bearish"
        ? "is-bear"
        : "is-neutral";

  const tapeBySym = new Map<string, TapeTickerPulse>();
  for (const row of marketTape) {
    tapeBySym.set(row.symbol.toUpperCase(), row);
  }

  const tickers = (event.tickers ?? []).slice(0, 3);
  const markets = matchedMarkets.slice(0, 2);
  const wireCount = Math.max(1, event.uniquePublishers ?? 1);
  const hasCorroboration = wireCount >= 2;

  type RightNode = {
    id: string;
    kind: "ticker" | "market" | "action";
    label: string;
    meta: string;
    tone?: "bull" | "bear" | "neutral" | "accent";
    onClick: () => void;
  };

  const rightNodes: RightNode[] = [];
  for (const tk of tickers) {
    const tape = tapeBySym.get(tk.toUpperCase());
    const chg = tape?.change24hPct;
    const delta =
      typeof chg === "number" && Number.isFinite(chg)
        ? formatSignedDeltaPct(chg)
        : t("Open Chart");
    const nodeTone =
      typeof chg === "number" && chg > 0.15
        ? "bull"
        : typeof chg === "number" && chg < -0.15
          ? "bear"
          : "neutral";
    rightNodes.push({
      id: `tk-${tk}`,
      kind: "ticker",
      label: tk,
      meta: delta,
      tone: nodeTone,
      onClick: () => onOpenTickerChart(tk, event.sentiment),
    });
  }

  for (const mkt of markets) {
    rightNodes.push({
      id: `mkt-${mkt.id}`,
      kind: "market",
      label: truncateText(mkt.question, 22),
      meta: `YES ${formatProbPct(mkt.yesProb)}`,
      tone: "accent",
      onClick: () => {
        if (onTradeMarket) onTradeMarket(mkt);
      },
    });
  }

  rightNodes.push({
    id: "act-dag",
    kind: "action",
    label: t("Automate DAG"),
    meta: t("Build DAG"),
    tone: "accent",
    onClick: () => onCreateAlertFromEvent(event),
  });

  const viewH = Math.max(210, rightNodes.length * 46 + 24);
  const centerY = viewH / 2;
  const srcY = hasCorroboration ? centerY - 30 : centerY;
  const corrobY = centerY + 34;

  const rightStep =
    rightNodes.length > 1 ? (viewH - 52) / (rightNodes.length - 1) : 0;
  const rightPositions = rightNodes.map((_, idx) =>
    rightNodes.length === 1 ? centerY : 26 + idx * rightStep,
  );

  const storySubtitle =
    event.catalyst && event.catalyst !== "general"
      ? formatCatalystLabel(event.catalyst)
      : event.category.toUpperCase();
  const scoreBadge =
    event.importance && event.importance > 0
      ? `Imp ${event.importance}`
      : `Urg ${Math.round(event.urgency * 100)}%`;

  return (
    <div
      className="nws-impact-graph"
      data-testid="story-impact-graph"
      aria-label={t("Impact Graph")}
    >
      <svg
        viewBox={`0 0 460 ${viewH}`}
        className="nws-impact-svg"
        role="img"
        aria-label={t("Impact Graph")}
      >
        <path
          d={`M 118 ${srcY} C 148 ${srcY}, 148 ${centerY}, 172 ${centerY}`}
          className="nws-impact-edge"
        />
        {hasCorroboration && (
          <path
            d={`M 118 ${corrobY} C 148 ${corrobY}, 148 ${centerY}, 172 ${centerY}`}
            className="nws-impact-edge is-dashed"
          />
        )}

        {rightNodes.map((node, idx) => {
          const ty = rightPositions[idx];
          const edgeClass =
            node.kind === "action"
              ? "nws-impact-edge is-accent"
              : node.kind === "market"
                ? "nws-impact-edge is-market"
                : `nws-impact-edge ${toneClass}`;
          return (
            <path
              key={`edge-${node.id}`}
              d={`M 284 ${centerY} C 314 ${centerY}, 312 ${ty}, 332 ${ty}`}
              className={edgeClass}
            />
          );
        })}

        {/* Primary source node */}
        <g transform={`translate(10, ${srcY - 22})`}>
          <rect
            width="108"
            height="44"
            rx="6"
            className="nws-impact-node is-source"
          />
          <text x="10" y="18" className="nws-impact-title">
            {truncateText(event.sourceName || t("Source"), 15)}
          </text>
          <text x="10" y="34" className="nws-impact-sub">
            {event.lane === "fast"
              ? `FAST · Cred ${event.credibility ?? 70}`
              : `Cred ${event.credibility ?? 70}`}
          </text>
        </g>

        {/* Optional corroborating wires node */}
        {hasCorroboration && (
          <g transform={`translate(10, ${corrobY - 20})`}>
            <rect
              width="108"
              height="40"
              rx="6"
              className="nws-impact-node is-corrob"
            />
            <text x="10" y="17" className="nws-impact-title">
              {`+${wireCount - 1} ${t("wires")}`}
            </text>
            <text x="10" y="32" className="nws-impact-sub">
              {t("Corroborating wires")}
            </text>
          </g>
        )}

        {/* Center story hub */}
        <g transform={`translate(172, ${centerY - 30})`}>
          <rect
            width="112"
            height="60"
            rx="8"
            className={`nws-impact-node is-hub ${toneClass}`}
          />
          <text x="10" y="20" className="nws-impact-hub-tag">
            {truncateText(storySubtitle, 15)}
          </text>
          <text x="10" y="37" className="nws-impact-title">
            {truncateText(event.title, 15)}
          </text>
          <text x="10" y="51" className="nws-impact-sub">
            {`${scoreBadge} · ${event.sentiment}`}
          </text>
        </g>

        {/* Impact target nodes (tickers, Polymarket odds, DAG automation) */}
        {rightNodes.map((node, idx) => {
          const ty = rightPositions[idx];
          const toneCls =
            node.tone === "bull"
              ? "is-bull"
              : node.tone === "bear"
                ? "is-bear"
                : node.tone === "accent"
                  ? "is-accent"
                  : "";
          return (
            <g
              key={node.id}
              transform={`translate(332, ${ty - 19})`}
              className="nws-impact-clickable"
              role="button"
              tabIndex={0}
              data-testid={`impact-node-${node.id}`}
              onClick={node.onClick}
              onKeyDown={(e) => {
                if (e.key === "Enter" || e.key === " ") {
                  e.preventDefault();
                  node.onClick();
                }
              }}
            >
              <rect
                width="120"
                height="38"
                rx="6"
                className={`nws-impact-node is-target ${toneCls}`}
              />
              <text x="9" y="16" className="nws-impact-title">
                {truncateText(node.label, 17)}
              </text>
              <text x="9" y="30" className={`nws-impact-sub ${toneCls}`}>
                {truncateText(node.meta, 18)}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
