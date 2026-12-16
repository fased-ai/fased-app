import type { UserChartMarker } from "./MineMarketChart";

const priority = {
  live: 0,
  active: 1,
  settling: 2,
  queued: 3,
  settled: 4,
  planned: 5,
};
export function orderedPositions(markers: readonly UserChartMarker[]) {
  return [...markers].sort(
    (a, b) => priority[a.kind] - priority[b.kind] || b.time - a.time,
  );
}
export function positionLabel(m: UserChartMarker, compact = false) {
  const ranges = [
    ...new Set(m.ranges?.filter((i) => Number.isInteger(i) && i >= 0 && i < 5)),
  ].sort();
  const winner =
    m.kind === "settled" && m.winningRange != null
      ? "ABCDE"[m.winningRange]
      : undefined;
  const name =
    winner ||
    (ranges.length === 5 ? "Wide" : ranges.map((i) => "ABCDE"[i]).join(""));
  return [
    compact && winner ? "" : m.kind,
    compact && !winner ? "" : name,
    m.committedSol != null ? m.committedSol + " SOL" : "",
  ]
    .filter(Boolean)
    .join(" · ");
}
export type PositionPin = {
  slot: number;
  x: number;
  y: number;
  width: number;
  anchor: number;
};
export function layoutMinePositions(
  markers: readonly UserChartMarker[],
  timeToX: (time: number) => number | null | undefined,
  width: number,
  height: number,
) {
  const pins: PositionPin[] = [];
  const right = Math.floor(width) - 56;
  if (right < 114 || height < 68) return pins;
  const size = Math.min(right - 6, right < 330 ? 144 : 184);
  const lanes = height >= 150 ? 2 : 1;
  for (const m of orderedPositions(markers)) {
    const at = timeToX(m.time);
    if (at == null || !Number.isFinite(at) || at < 0 || at > right) continue;
    const x = Math.max(3, Math.min(Math.round(at) - 12, right - size - 3));
    for (let lane = 0; lane < lanes; lane++) {
      const y = 8 + lane * 30;
      if (pins.some((p) => p.y === y && Math.abs(p.x - x) < size + 4)) continue;
      pins.push({
        slot: m.roundSlot,
        x,
        y,
        width: size,
        anchor: Math.round(at) - x,
      });
      break;
    }
  }
  return pins;
}
