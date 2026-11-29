import { describe, expect, it } from "vitest";
import {
  defaultDefaultsForDomain,
  formatCronHuman,
  formatEventTopicLabel,
  formatTaskSchedule,
  needsStepUpToActivate,
  taskApprovalLabel,
  taskDomainLabel,
  taskEdgeConditionLabel,
  taskExecModeLabel,
  taskStatusLabel,
} from "./tasks";

describe("tasks formatters and defaults", () => {
  it("formats cron expressions and schedules in human language", () => {
    expect(formatCronHuman("0 1 * * *")).toBe("Daily at 01:00");
    expect(formatCronHuman("0 8 * * 1-5")).toBe("Weekdays at 08:00");
    expect(formatCronHuman("0 */4 * * *")).toBe("Every 4h");
    expect(formatCronHuman("*/15 * * * *")).toBe("Every 15m");
    expect(formatCronHuman("0 9 * * 1")).toBe("Weekly Mon 09:00");

    expect(
      formatTaskSchedule({
        scheduleKind: "interval",
        scheduleSpec: { intervalSec: 600 },
      }),
    ).toBe("Every 10m");
    expect(
      formatTaskSchedule({
        scheduleKind: "event",
        scheduleSpec: { eventFilter: "world.urgent" },
      }),
    ).toBe("Breaking news");
    expect(formatEventTopicLabel("market.tick")).toBe("Market update");
    expect(formatEventTopicLabel("mining.round.opened")).toBe("Mining round");
  });

  it("maps internal codes to plain human labels", () => {
    expect(taskStatusLabel("killed")).toBe("Stopped");
    expect(taskDomainLabel("notifications")).toBe("Alerts");
    expect(taskExecModeLabel("standalone")).toBe("Rules");
    expect(taskExecModeLabel("hybrid")).toBe("Rules + AI");
    expect(taskApprovalLabel("semi_auto")).toBe("Review first");
    expect(taskEdgeConditionLabel("on_signal")).toBe("When signal fires");
    expect(defaultDefaultsForDomain("trading")).toEqual({
      personaId: "trader",
      strategyId: "trend",
    });
  });

  it("requires step-up for tainted or automatic wallet tasks", () => {
    expect(
      needsStepUpToActivate({
        approvalPolicy: "auto",
        executionBinding: { walletHandle: "@wallet:w1" },
      }),
    ).toBe(true);
    expect(
      needsStepUpToActivate({
        approvalPolicy: "manual",
        executionBinding: {},
        tainted: true,
      }),
    ).toBe(true);
    expect(
      needsStepUpToActivate({
        approvalPolicy: "semi_auto",
        executionBinding: { walletHandle: "@wallet:w1" },
      }),
    ).toBe(false);
  });
});
