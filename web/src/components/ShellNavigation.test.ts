import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  formatAutoLockCountdown,
  isMorePageActive,
  nextAutoLockTickMs,
  shellMorePages,
  shellPages,
  visibleShellPaths,
} from "./ShellNavigation";

describe("ShellNavigation consolidated top bar", () => {
  it("keeps CoreContext session activity non-reactive so API calls never trigger 5s re-fetches", () => {
    const coreSrc = fs.readFileSync(
      path.resolve(__dirname, "../core.tsx"),
      "utf8",
    );
    const navSrc = fs.readFileSync(
      path.resolve(__dirname, "./ShellNavigation.tsx"),
      "utf8",
    );
    expect(coreSrc).toContain("getSessionLastActivityMs");
    expect(coreSrc).not.toContain("setSessionLastActivityMs");
    expect(navSrc).toContain("core.getSessionLastActivityMs()");
    expect(navSrc).not.toContain("core.sessionLastActivityMs");
  });

  it("exposes strictly the six canonical primary workspaces with zero legacy terminals or dev harnesses", () => {
    const visible = visibleShellPaths(
      "ready",
      { walletSigner: true, financialExecution: true },
      false,
    );
    const paths = visible.map((p) => p.path);
    expect(paths).toEqual([
      "mine",
      "trade",
      "tasks",
      "news",
      "chat",
      "wallets/overview",
    ]);
    expect(shellPages.map((p) => p.name)).toEqual([
      "Mine",
      "Trade",
      "Tasks",
      "News",
      "Chat",
      "Wallets",
    ]);
    expect(paths).not.toContain("terminals/satcoin");
    expect(paths).not.toContain("terminals/jupiter");
    expect(paths).not.toContain("terminals/hyperliquid");
    expect(paths).not.toContain("network");
    expect(paths).not.toContain("agents/memory");
    expect(paths).not.toContain("agents/news");
  });

  it("exposes decoupled full-screen hubs in the extensible More dropdown registry", () => {
    expect(shellMorePages.map((p) => p.name)).toEqual([
      "Strategies",
      "Journal",
      "Data & APIs",
      "Notifications",
      "Agents",
    ]);
    expect(shellMorePages.map((p) => p.path)).toEqual([
      "strategies",
      "journal",
      "data/ai",
      "notifications/inbox",
      "chat/agents",
    ]);
    expect(isMorePageActive("strategies", shellMorePages[0])).toBe(true);
    expect(isMorePageActive("strategies/indicators", shellMorePages[0])).toBe(
      true,
    );
    expect(isMorePageActive("journal", shellMorePages[1])).toBe(true);
    expect(isMorePageActive("data/exchanges", shellMorePages[2])).toBe(true);
    expect(isMorePageActive("notifications/rules", shellMorePages[3])).toBe(
      true,
    );
    expect(isMorePageActive("chat/agents", shellMorePages[4])).toBe(true);
    expect(isMorePageActive("chat", shellMorePages[4])).toBe(false);
  });

  it("formats compact session auto-lock countdowns cleanly", () => {
    expect(formatAutoLockCountdown(7200)).toBe("2h0m");
    expect(formatAutoLockCountdown(3661)).toBe("1h1m");
    expect(formatAutoLockCountdown(1800)).toBe("30m");
    expect(formatAutoLockCountdown(299)).toBe("4:59");
    expect(formatAutoLockCountdown(45)).toBe("0:45");
    expect(formatAutoLockCountdown(-5)).toBe("0:00");
  });

  it("adapts auto-lock tick cadence to 60s above 5m, 1s under 5m, and 10s at expiry", () => {
    expect(nextAutoLockTickMs(0)).toBe(10_000);
    expect(nextAutoLockTickMs(-12)).toBe(10_000);
    expect(nextAutoLockTickMs(60)).toBe(1_000);
    expect(nextAutoLockTickMs(300)).toBe(1_000);
    expect(nextAutoLockTickMs(345)).toBe(45_000);
    expect(nextAutoLockTickMs(600)).toBe(60_000);
    expect(nextAutoLockTickMs(3600)).toBe(60_000);
  });
});
