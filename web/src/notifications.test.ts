import { afterEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_NOTIFICATION_PREFERENCES,
  normalizeNotificationPreferences,
  resolveDismissDurationMs,
  resolveEffectiveNotificationStyle,
  resolveNotificationSource,
  serverNotificationToPush,
} from "./notifications";
import { shouldSuppressOSPushForVisibleTab } from "./os-notifications";

describe("unified notifications engine helpers", () => {
  it("only links trusted approval alerts to their exact decision", () => {
    const notice = {
      id: "n",
      kind: "approval",
      category: "approval",
      title: "Review",
      body: "",
      severity: "warn",
      urgency: 1,
      read: false,
      untrusted: false,
      createdAt: 1,
      metadataJson: JSON.stringify({ approvalId: "a" }),
    };
    expect(serverNotificationToPush(notice).approvalId).toBe("a");
    for (const change of [
      { untrusted: true },
      { category: "news" },
      { metadataJson: "{" },
      { metadataJson: '{"approvalId":42}' },
    ]) {
      expect(
        serverNotificationToPush({ ...notice, ...change }).approvalId,
      ).toBeUndefined();
    }
  });

  it("normalizes preferences and preserves safe defaults", () => {
    const prefs = normalizeNotificationPreferences({
      soundMode: "all",
      maxVisibleToasts: 99,
      osPushOnlyWhenHidden: false,
      engines: {
        ...DEFAULT_NOTIFICATION_PREFERENCES.engines,
        news: {
          ...DEFAULT_NOTIFICATION_PREFERENCES.engines.news,
          style: "toast",
          minUrgency: 1.8,
        },
      },
    });
    expect(prefs.maxVisibleToasts).toBe(4);
    expect(prefs.osPushOnlyWhenHidden).toBe(false);
    expect(prefs.engines.news.style).toBe("toast");
    expect(prefs.engines.news.minUrgency).toBe(1);
    expect(prefs.engines.mine.style).toBe("toast");
    expect(prefs.engines.tasks.style).toBe("pill");
  });

  it("enforces distinct engine styles and critical safety upgrades", () => {
    expect(
      resolveEffectiveNotificationStyle(
        { source: "mine", tone: "success" },
        DEFAULT_NOTIFICATION_PREFERENCES.engines.mine,
      ),
    ).toBe("toast");
    expect(
      resolveEffectiveNotificationStyle(
        { source: "news", tone: "info" },
        DEFAULT_NOTIFICATION_PREFERENCES.engines.news,
      ),
    ).toBe("ticker");
    expect(
      resolveEffectiveNotificationStyle(
        { source: "tasks", eventKey: "runs", tone: "info" },
        DEFAULT_NOTIFICATION_PREFERENCES.engines.tasks,
      ),
    ).toBe("pill");
    expect(
      resolveEffectiveNotificationStyle(
        { source: "tasks", category: "approval", tone: "warn" },
        DEFAULT_NOTIFICATION_PREFERENCES.engines.tasks,
      ),
    ).toBe("action_card");
    expect(
      resolveEffectiveNotificationStyle(
        {
          source: "wallets",
          eventKey: "signer",
          severity: "critical",
          tone: "error",
        },
        DEFAULT_NOTIFICATION_PREFERENCES.engines.wallets,
      ),
    ).toBe("banner");
    expect(
      resolveEffectiveNotificationStyle(
        {
          source: "wallets",
          eventKey: "rpc",
          severity: "critical",
          tone: "error",
          styleOverride: "toast",
        },
        DEFAULT_NOTIFICATION_PREFERENCES.engines.wallets,
      ),
    ).toBe("toast");
  });

  it("maps legacy kinds to canonical sources and computes persistent/preset durations", () => {
    expect(resolveNotificationSource("", "wen_mining")).toBe("mine");
    expect(resolveNotificationSource("", "fasedscript")).toBe("trade");
    expect(resolveNotificationSource("", "prediction")).toBe("news");
    expect(resolveNotificationSource("", "kill_switch")).toBe("tasks");
    expect(resolveNotificationSource("", "custody_lock")).toBe("wallets");

    expect(resolveDismissDurationMs("normal", "warn", "action_card")).toBe(0);
    expect(resolveDismissDurationMs("normal", "error", "banner")).toBe(0);
    expect(resolveDismissDurationMs("short", "info", "toast")).toBe(5200);
    expect(resolveDismissDurationMs("long", "info", "pill")).toBe(6525);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("suppresses OS push notifications when the tab is visible and focused and deduction flag is enabled", () => {
    vi.stubGlobal("document", {
      visibilityState: "visible",
      hasFocus: () => true,
    });
    expect(shouldSuppressOSPushForVisibleTab(true)).toBe(true);
    expect(shouldSuppressOSPushForVisibleTab(false)).toBe(false);
    vi.stubGlobal("document", {
      visibilityState: "visible",
      hasFocus: () => false,
    });
    expect(shouldSuppressOSPushForVisibleTab(true)).toBe(false);
  });
});

it("keeps account details and order amounts off the lock screen", async () => {
  const { dispatchOSNotification } = await import("./os-notifications");
  const shown: unknown[] = [];
  class FakeNotification {
    static permission = "granted";
    constructor(title: string, options: unknown) {
      shown.push({ title, options });
    }
  }
  vi.stubGlobal("window", { Notification: FakeNotification });
  try {
    expect(
      dispatchOSNotification(
        "wallet-A",
        "Withdraw 200 USDC",
        "Secret account detail",
        true,
      ),
    ).toBe(true);
    expect(JSON.stringify(shown)).not.toMatch(
      /200 USDC|Secret account|wallet-A/,
    );
  } finally {
    vi.unstubAllGlobals();
  }
});
