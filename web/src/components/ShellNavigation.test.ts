import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import {
  formatAutoLockCountdown,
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

  it("exposes strictly the five canonical primary workspaces with zero legacy terminals or dev harnesses", () => {
    const visible = visibleShellPaths(
      "ready",
      { walletSigner: true, financialExecution: true },
      false,
    );
    const paths = visible.map((p) => p.path);
    expect(paths).toEqual(["mine", "trade", "tasks", "news", "chat"]);
    expect(shellPages.map((p) => p.name)).toEqual([
      "Mine",
      "Trade",
      "Tasks",
      "News",
      "Chat",
    ]);
    expect(paths).not.toContain("terminals/satcoin");
    expect(paths).not.toContain("terminals/jupiter");
    expect(paths).not.toContain("terminals/hyperliquid");
    expect(paths).not.toContain("network");
    expect(paths).not.toContain("agents/memory");
    expect(paths).not.toContain("agents/news");
  });

  it("formats compact session auto-lock countdowns cleanly", () => {
    expect(formatAutoLockCountdown(7200)).toBe("2h0m");
    expect(formatAutoLockCountdown(3661)).toBe("1h1m");
    expect(formatAutoLockCountdown(1800)).toBe("30m");
    expect(formatAutoLockCountdown(299)).toBe("4:59");
    expect(formatAutoLockCountdown(45)).toBe("0:45");
    expect(formatAutoLockCountdown(-5)).toBe("0:00");
  });
});
