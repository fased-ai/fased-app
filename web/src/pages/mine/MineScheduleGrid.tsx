import { useMemo, useState } from "react";
import { Dialog } from "../../components/shared";
import { useUI } from "../../ui-preferences";
import type { ScheduleMode } from "../../wen-mining";
import { computeMiningBudget, hasConsecutiveSlots } from "./mine-budget";
import { formatSolHuman } from "./mine-format";

export interface ScheduleDraft {
  horizonLabel: "4h" | "12h" | "24h" | "7d" | "30d";
  scheduleMode: ScheduleMode;
  startMode: "now" | "next" | "plus2";
  selectedOffsets: number[];
  everyN: number;
  cycleOn: number;
  cycleOff: number;
  randomCount: number;
  randomSeed: number;
  maxRounds: number;
  rollingBudget: boolean;
}

const ROUND_MS = 600_000;
const ENTRY_CUTOFF_MS = 60_000;
export const SESSION_ENTRY_LEAD_MS = 30_000;

export function scheduleEntryClosed(
  startsAtMs: number,
  now = Date.now(),
  leadMs = SESSION_ENTRY_LEAD_MS,
): boolean {
  return startsAtMs + ROUND_MS - ENTRY_CUTOFF_MS <= now + leadMs;
}

export const HORIZON_HOURS: Record<ScheduleDraft["horizonLabel"], number> = {
  "4h": 4,
  "12h": 12,
  "24h": 24,
  "7d": 168,
  "30d": 720,
};

export function createRandomSeed(): number {
  if (typeof crypto !== "undefined" && crypto.getRandomValues) {
    const arr = new Uint32Array(1);
    crypto.getRandomValues(arr);
    return arr[0] || 1;
  }
  return Math.floor(Math.random() * 0x7fffffff) + 1;
}

function mulberry32(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export function openScheduleStartMs(
  nowMs = Date.now(),
  leadMs = SESSION_ENTRY_LEAD_MS,
): number {
  const floor = Math.floor(nowMs / ROUND_MS) * ROUND_MS;
  return scheduleEntryClosed(floor, nowMs, leadMs) ? floor + ROUND_MS : floor;
}

export function shiftChooseOffsets(
  offsets: readonly number[],
  fromMode: ScheduleDraft["startMode"],
  toMode: ScheduleDraft["startMode"],
  totalSlots: number,
): number[] {
  const step = (m: ScheduleDraft["startMode"]) =>
    m === "plus2" ? 2 : m === "next" ? 1 : 0;
  const delta = step(fromMode) - step(toMode);
  const shifted = offsets
    .map((i) => i + delta)
    .filter((i) => Number.isInteger(i) && i >= 0 && i < totalSlots);
  return shifted.length > 0 ? shifted : [0];
}

function formatHm(ms: number): string {
  return new Intl.DateTimeFormat(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function formatDateKey(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

function formatDateLabel(ms: number): string {
  return new Intl.DateTimeFormat(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(ms);
}

function localTz(ms: number): string {
  try {
    return (
      new Intl.DateTimeFormat("en-US", { timeZoneName: "short" })
        .formatToParts(ms)
        .find((p) => p.type === "timeZoneName")?.value ?? ""
    );
  } catch {
    return "";
  }
}

export function computeScheduledOffsets(draft: ScheduleDraft): number[] {
  const totalSlots = HORIZON_HOURS[draft.horizonLabel] * 6;
  const maxR = Math.max(1, Math.min(totalSlots, draft.maxRounds || 1));

  if (draft.scheduleMode === "choose") {
    const clean = [
      ...new Set(
        draft.selectedOffsets.filter(
          (o) => Number.isInteger(o) && o >= 0 && o < totalSlots,
        ),
      ),
    ].sort((a, b) => a - b);
    return clean.slice(0, maxR);
  }

  if (maxR === 1) return [0];

  const out: number[] = [];
  if (draft.scheduleMode === "cycle") {
    const on = Math.max(1, draft.cycleOn);
    const off = Math.max(1, draft.cycleOff);
    const period = on + off;
    for (let i = 0; i < totalSlots && out.length < maxR; i++) {
      if (i % period < on) out.push(i);
    }
    return out;
  }

  if (draft.scheduleMode === "random") {
    const days = Math.ceil(totalSlots / 144);
    const perDay = Math.max(1, Math.min(144, draft.randomCount));
    const rng = mulberry32(draft.randomSeed || 1337);
    for (let d = 0; d < days && out.length < maxR; d++) {
      const first = d * 144;
      const last = Math.min(first + 144, totalSlots);
      const pool: number[] = [];
      for (let i = first; i < last; i++) pool.push(i);
      for (let i = pool.length - 1; i > 0; i--) {
        const j = Math.floor(rng() * (i + 1));
        [pool[i], pool[j]] = [pool[j], pool[i]];
      }
      const picks = pool.slice(0, Math.min(perDay, maxR - out.length));
      out.push(...picks);
    }
    return out.sort((a, b) => a - b);
  }

  const every = Math.max(1, draft.everyN);
  for (let i = 0; i < totalSlots && out.length < maxR; i += every) {
    out.push(i);
  }
  return out;
}

export function computeScheduledSlots(
  draft: ScheduleDraft,
  currentSlot: number,
): number[] {
  const startOffset =
    draft.startMode === "plus2" ? 2 : draft.startMode === "next" ? 1 : 0;
  return computeScheduledOffsets(draft).map(
    (o) => currentSlot + startOffset + o,
  );
}

export function describeSchedulePattern(
  draft: ScheduleDraft,
  roundsCount: number,
): string | null {
  if (draft.scheduleMode === "choose") return "Custom";
  if (draft.scheduleMode === "cycle") {
    return `Cycle ${draft.cycleOn}/${draft.cycleOff}`;
  }
  if (draft.scheduleMode === "random") return "Random";
  if (draft.everyN > 1 && roundsCount > 1) return `Every ${draft.everyN}`;
  return null;
}

interface MineScheduleGridProps {
  draft: ScheduleDraft;
  currentSlot: number;
  amountStr: string;
  weightsBps: readonly number[];
  onChange: (next: ScheduleDraft) => void;
  onClose: () => void;
}

export function MineScheduleGrid({
  draft,
  amountStr,
  weightsBps,
  onChange,
  onClose,
}: MineScheduleGridProps) {
  const { t } = useUI();
  const [day, setDay] = useState(0);

  const totalSlots = HORIZON_HOURS[draft.horizonLabel] * 6;
  const days = Math.max(1, Math.ceil(totalSlots / 144));
  const currentDay = Math.min(day, days - 1);
  const first = currentDay * 144;
  const last = Math.min(first + 144, totalSlots);

  const startOffset =
    draft.startMode === "plus2" ? 2 : draft.startMode === "next" ? 1 : 0;
  // Keep entry-window timestamps for scheduleEntryClosed and add +ROUND_MS for observation labels.
  const entryStartMs = openScheduleStartMs() + startOffset * ROUND_MS;
  const startMs = entryStartMs + ROUND_MS;
  const nowMs = Date.now();

  const isMulti = draft.maxRounds > 1 || draft.scheduleMode === "choose";
  const selectedOffsets = useMemo(
    () => computeScheduledOffsets(draft),
    [draft],
  );
  const activeSet = useMemo(() => new Set(selectedOffsets), [selectedOffsets]);

  const budget = useMemo(
    () =>
      computeMiningBudget({
        depositInput: amountStr,
        weightsBps,
        roundsCount: Math.max(1, selectedOffsets.length),
        consecutive: hasConsecutiveSlots(selectedOffsets),
      }),
    [amountStr, weightsBps, selectedOffsets],
  );

  const integer = (raw: string, fallback: number, max: number) => {
    const v = Number(raw);
    return Number.isSafeInteger(v) ? Math.max(1, Math.min(v, max)) : fallback;
  };

  const setHorizon = (h: ScheduleDraft["horizonLabel"]) => {
    setDay(0);
    const nextSlots = HORIZON_HOURS[h] * 6;
    const nextOn = Math.min(draft.cycleOn, nextSlots - 1);
    onChange({
      ...draft,
      horizonLabel: h,
      maxRounds: Math.min(draft.maxRounds, nextSlots),
      everyN: Math.min(draft.everyN, nextSlots),
      cycleOn: nextOn,
      cycleOff: Math.min(draft.cycleOff, Math.max(1, nextSlots - nextOn)),
      selectedOffsets: draft.selectedOffsets.filter((o) => o < nextSlots),
    });
  };

  const selectPattern = (mode: ScheduleMode) => {
    if (mode === "choose") {
      const seedSelected =
        draft.scheduleMode !== "choose" &&
        draft.selectedOffsets.length <= 1 &&
        selectedOffsets.length > 1
          ? selectedOffsets
          : draft.selectedOffsets.length > 0
            ? draft.selectedOffsets
            : [0];
      onChange({
        ...draft,
        scheduleMode: "choose",
        maxRounds: Math.max(draft.maxRounds, seedSelected.length),
        selectedOffsets: seedSelected,
      });
    } else {
      onChange({ ...draft, scheduleMode: mode });
    }
  };

  const toggleCell = (offset: number) => {
    const exists = draft.selectedOffsets.includes(offset);
    const chosen = exists
      ? draft.selectedOffsets.filter((o) => o !== offset)
      : [...draft.selectedOffsets, offset].sort((a, b) => a - b);
    onChange({
      ...draft,
      scheduleMode: "choose",
      maxRounds: Math.max(draft.maxRounds, chosen.length),
      selectedOffsets: chosen,
    });
  };

  const toggleStartNext = () => {
    setDay(0);
    const nextStart: ScheduleDraft["startMode"] =
      draft.startMode === "now" ? "next" : "now";
    const nextSelected =
      draft.scheduleMode === "choose"
        ? shiftChooseOffsets(
            draft.selectedOffsets,
            draft.startMode,
            nextStart,
            totalSlots,
          )
        : draft.selectedOffsets;
    onChange({
      ...draft,
      startMode: nextStart,
      selectedOffsets: nextSelected,
    });
  };

  return (
    <Dialog
      title={t("Schedule")}
      className="mine-dialog"
      onClose={onClose}
      wide
    >
      <section className="wrx-schedule-dialog" aria-label="Schedule settings">
        <h3>{t("Rounds")}</h3>
        <div
          className="wrx-segments"
          role="group"
          aria-label="Single or multiple rounds"
        >
          <button
            type="button"
            aria-pressed={!isMulti}
            onClick={() =>
              onChange({
                ...draft,
                scheduleMode: "every",
                everyN: 1,
                maxRounds: 1,
              })
            }
          >
            {t("One round")}
          </button>
          <button
            type="button"
            aria-pressed={isMulti}
            onClick={() =>
              onChange({
                ...draft,
                maxRounds: Math.max(
                  2,
                  draft.scheduleMode === "choose"
                    ? Math.max(2, draft.selectedOffsets.length)
                    : Math.min(6, totalSlots),
                ),
              })
            }
          >
            {t("Multiple rounds")}
          </button>
        </div>

        {isMulti && (
          <section className="wrx-round-editor" aria-label="Round editor">
            <h3>{t("Duration")}</h3>
            <div
              className="wrx-segments wrx-round-segments"
              role="group"
              aria-label="Schedule duration"
            >
              {(["4h", "12h", "24h", "7d", "30d"] as const).map((h) => (
                <button
                  key={h}
                  type="button"
                  aria-pressed={draft.horizonLabel === h}
                  onClick={() => setHorizon(h)}
                >
                  {h}
                </button>
              ))}
            </div>

            <h3>{t("Pattern")}</h3>
            <div
              className="wrx-segments wrx-round-segments"
              role="group"
              aria-label={t("Schedule pattern")}
            >
              {(
                [
                  ["every", "Every"],
                  ["choose", "Choose"],
                  ["random", "Random"],
                  ["cycle", "Cycle"],
                ] as const
              ).map(([k, lbl]) => (
                <button
                  key={k}
                  type="button"
                  aria-pressed={draft.scheduleMode === k}
                  onClick={() => selectPattern(k)}
                >
                  {t(lbl)}
                </button>
              ))}
            </div>

            <div className="wrx-round-settings">
              {draft.scheduleMode === "every" && (
                <label>
                  {t("Every")}{" "}
                  <input
                    type="number"
                    min={1}
                    max={totalSlots}
                    value={draft.everyN}
                    onChange={(e) =>
                      onChange({
                        ...draft,
                        everyN: integer(e.target.value, 1, totalSlots),
                      })
                    }
                  />{" "}
                  rounds
                </label>
              )}
              {draft.scheduleMode === "cycle" && (
                <>
                  <label>
                    {t("Mine")}{" "}
                    <input
                      type="number"
                      min={1}
                      max={Math.max(1, totalSlots - 1)}
                      value={draft.cycleOn}
                      onChange={(e) =>
                        onChange({
                          ...draft,
                          cycleOn: integer(
                            e.target.value,
                            1,
                            Math.max(1, totalSlots - draft.cycleOff),
                          ),
                        })
                      }
                    />{" "}
                    rounds
                  </label>
                  <label>
                    {t("Skip")}{" "}
                    <input
                      type="number"
                      min={1}
                      max={Math.max(1, totalSlots - 1)}
                      value={draft.cycleOff}
                      onChange={(e) =>
                        onChange({
                          ...draft,
                          cycleOff: integer(
                            e.target.value,
                            1,
                            Math.max(1, totalSlots - draft.cycleOn),
                          ),
                        })
                      }
                    />{" "}
                    rounds
                  </label>
                </>
              )}
              {draft.scheduleMode === "random" && (
                <>
                  <label>
                    <input
                      type="number"
                      min={1}
                      max={144}
                      value={draft.randomCount}
                      onChange={(e) =>
                        onChange({
                          ...draft,
                          randomCount: integer(e.target.value, 1, 144),
                        })
                      }
                    />{" "}
                    per day
                  </label>
                  <button
                    type="button"
                    onClick={() =>
                      onChange({ ...draft, randomSeed: createRandomSeed() })
                    }
                  >
                    {t("Shuffle")}
                  </button>
                </>
              )}
              <label>
                Max{" "}
                <input
                  type="number"
                  min={2}
                  max={totalSlots}
                  value={draft.maxRounds}
                  onChange={(e) =>
                    onChange({
                      ...draft,
                      maxRounds: Math.max(
                        2,
                        draft.scheduleMode === "choose"
                          ? draft.selectedOffsets.length
                          : 0,
                        integer(e.target.value, 2, totalSlots),
                      ),
                    })
                  }
                />{" "}
                rounds
              </label>
            </div>

            <div className="wrx-round-calendar-head">
              <button
                type="button"
                aria-label="Previous day"
                disabled={currentDay === 0}
                onClick={() => setDay((d) => Math.max(0, d - 1))}
              >
                ‹
              </button>
              <b>
                Day {currentDay + 1} of {days}
              </b>
              <button
                type="button"
                aria-label="Next day"
                disabled={currentDay + 1 >= days}
                onClick={() => setDay((d) => Math.min(days - 1, d + 1))}
              >
                ›
              </button>
              <span>
                {formatDateKey(startMs + first * ROUND_MS)} ·{" "}
                {localTz(startMs + first * ROUND_MS)}
              </span>
            </div>

            {days > 1 && (
              <div
                className="wrx-round-days"
                role="group"
                aria-label="Select day"
              >
                {Array.from({ length: days }, (_, idx) => {
                  const count = selectedOffsets.filter(
                    (o) => Math.floor(o / 144) === idx,
                  ).length;
                  return (
                    <button
                      key={idx}
                      type="button"
                      aria-label={`Day ${idx + 1} (${count} rounds)`}
                      aria-pressed={idx === currentDay}
                      onClick={() => setDay(idx)}
                    >
                      {idx + 1}
                      {count > 0 && <i aria-hidden="true" />}
                    </button>
                  );
                })}
              </div>
            )}

            <div
              className="wrx-round-calendar"
              role="group"
              aria-label={`Day ${currentDay + 1} 10-minute rounds`}
            >
              {Array.from(
                { length: Math.ceil((last - first) / 6) },
                (_, row) => {
                  const base = first + row * 6;
                  return (
                    <div className="wrx-round-calendar-row" key={base}>
                      <time>{formatHm(startMs + base * ROUND_MS)}</time>
                      {Array.from(
                        { length: Math.min(6, last - base) },
                        (_, col) => {
                          const offset = base + col;
                          const entrySlotMs = entryStartMs + offset * ROUND_MS;
                          const label = formatDateLabel(entrySlotMs + ROUND_MS);
                          const isSelected = activeSet.has(offset);
                          const closed = scheduleEntryClosed(
                            entrySlotMs,
                            nowMs,
                          );
                          return draft.scheduleMode === "choose" ? (
                            <button
                              key={offset}
                              type="button"
                              className="wrx-round-cell"
                              aria-label={label}
                              title={label}
                              aria-pressed={isSelected}
                              disabled={!isSelected && closed}
                              onClick={() => toggleCell(offset)}
                            />
                          ) : (
                            <span
                              key={offset}
                              className={`wrx-round-cell${isSelected ? " is-selected" : ""}`}
                              title={label}
                              aria-label={`${label}: ${isSelected ? "selected" : "skipped"}`}
                            />
                          );
                        },
                      )}
                    </div>
                  );
                },
              )}
            </div>

            <div className="wrx-round-summary">
              <span>{selectedOffsets.length} selected</span>
              <button type="button" onClick={toggleStartNext}>
                {draft.startMode === "now"
                  ? t("Start next round")
                  : t("Start current round")}
              </button>
            </div>
          </section>
        )}

        <dl className="wrx-schedule-summary-dl">
          <div>
            <dt>{t("Rounds")}</dt>
            <dd>{selectedOffsets.length}</dd>
          </div>
          <div>
            <dt>{t("Per round")}</dt>
            <dd>
              {budget.valid
                ? `${formatSolHuman(budget.perRoundLamports.toString())} SOL`
                : "—"}
            </dd>
          </div>
        </dl>

        <button
          type="button"
          className="wrx-primary wrx-dialog-done-btn"
          onClick={onClose}
        >
          {t("Done")}
        </button>
      </section>
    </Dialog>
  );
}
