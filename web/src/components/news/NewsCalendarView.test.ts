import { describe, expect, it } from "vitest";
import type { EconomicCalendarEvent } from "../../market-data";
import {
  buildCalendarWeeks,
  startOfUTCWeekMonday,
  utcDayKey,
} from "./NewsCalendarView";

describe("NewsCalendarView helpers", () => {
  it("aligns any date to Monday UTC", () => {
    // 2026-12-11 is a Friday -> Monday is 2026-12-07
    const fri = new Date("2026-12-11T15:30:00Z");
    expect(utcDayKey(startOfUTCWeekMonday(fri))).toBe("2026-12-07");
    // 2026-12-13 is a Sunday -> Monday is 2026-12-07
    const sun = new Date("2026-12-13T09:00:00Z");
    expect(utcDayKey(startOfUTCWeekMonday(sun))).toBe("2026-12-07");
  });

  it("buckets events deterministically into Mon..Sun weeks and marks today", () => {
    const nowMs = Date.parse("2026-12-11T12:00:00Z");
    const events: EconomicCalendarEvent[] = [
      {
        id: "ev-1",
        time: Math.floor(Date.parse("2026-12-11T13:30:00Z") / 1000),
        shortLabel: "US CPI",
        title: "US Consumer Price Index",
        country: "US",
        category: "Inflation",
        impact: "high",
      },
      {
        id: "ev-2",
        time: Math.floor(Date.parse("2026-12-16T19:00:00Z") / 1000),
        shortLabel: "FOMC",
        title: "FOMC Rate Decision",
        country: "US",
        category: "Rates",
        impact: "high",
      },
    ];
    const weeks = buildCalendarWeeks(events, 0, 2, nowMs);
    expect(weeks).toHaveLength(2);
    expect(weeks[0]).toHaveLength(7);
    expect(weeks[0][4].dayKey).toBe("2026-12-11");
    expect(weeks[0][4].isToday).toBe(true);
    expect(weeks[0][4].events.map((e) => e.id)).toEqual(["ev-1"]);
    expect(weeks[1][2].dayKey).toBe("2026-12-16");
    expect(weeks[1][2].events.map((e) => e.id)).toEqual(["ev-2"]);
  });
});
