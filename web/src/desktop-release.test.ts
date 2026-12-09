import { describe, expect, it } from "vitest";
import {
  formatByteSize,
  isDevBuildVersion,
  readDesktopReleaseCheck,
  readSelfUpdateStatus,
} from "./desktop-release";

function validView() {
  return {
    installedVersion: "0.1.36",
    latestVersion: "0.1.37",
    releaseTag: "v0.1.37-desktop",
    releaseUrl:
      "https://github.com/fased-ai/fased-app/releases/tag/v0.1.37-desktop",
    updateAvailable: true,
    signed: false,
    platform: "darwin",
    arch: "arm64",
    assets: [
      {
        name: "fased-app-0.1.37-macos-arm64.dmg",
        kind: "desktop",
        os: "darwin",
        arch: "arm64",
        url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.37-desktop/fased-app-0.1.37-macos-arm64.dmg",
        sha256: "b".repeat(64),
        bytes: 42_000_000,
      },
      {
        name: "SHA256SUMS.txt",
        kind: "checksums",
        os: "all",
        arch: "all",
        url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.37-desktop/SHA256SUMS.txt",
        sha256: "c".repeat(64),
        bytes: 1200,
      },
    ],
    checkedAt: 1795400000,
  };
}

describe("readDesktopReleaseCheck", () => {
  it("accepts a valid GitHub companion release view", () => {
    const parsed = readDesktopReleaseCheck(validView());
    expect(parsed.latestVersion).toBe("0.1.37");
    expect(parsed.assets).toHaveLength(2);
    expect(formatByteSize(42 * 1024 * 1024)).toBe("42.0 MB");
  });

  it("accepts a canonical vX.Y.Z release tag as well as -desktop companion tags", () => {
    const canonical = validView();
    canonical.latestVersion = "0.7.1";
    canonical.releaseTag = "v0.7.1";
    canonical.releaseUrl =
      "https://github.com/fased-ai/fased-app/releases/tag/v0.7.1";
    canonical.assets[0].url =
      "https://github.com/fased-ai/fased-app/releases/download/v0.7.1/fased-app-0.1.37-macos-arm64.dmg";
    canonical.assets[1].url =
      "https://github.com/fased-ai/fased-app/releases/download/v0.7.1/SHA256SUMS.txt";
    const parsed = readDesktopReleaseCheck({
      ...canonical,
      manifestVerified: true,
    });
    expect(parsed.releaseTag).toBe("v0.7.1");
    expect(parsed.manifestVerified).toBe(true);
    expect(() =>
      readDesktopReleaseCheck({ ...canonical, manifestVerified: "yes" }),
    ).toThrow();
  });

  it("rejects non-GitHub URLs, mismatched tags, and bad digests", () => {
    const evilUrl = validView();
    evilUrl.assets[0].url =
      "https://evil.example/releases/download/v0.1.37-desktop/fased-app.dmg";
    expect(() => readDesktopReleaseCheck(evilUrl)).toThrow();

    const evilTagUrl = validView();
    evilTagUrl.releaseUrl = "https://evil.example/tag/v0.1.37-desktop";
    expect(() => readDesktopReleaseCheck(evilTagUrl)).toThrow();

    const badHash = validView();
    badHash.assets[0].sha256 = "not-a-hash";
    expect(() => readDesktopReleaseCheck(badHash)).toThrow();

    const badTag = validView();
    badTag.releaseTag = "v0.1.38";
    expect(() => readDesktopReleaseCheck(badTag)).toThrow();
  });
});

describe("readSelfUpdateStatus", () => {
  it("parses valid status snapshots and normalizes optional fields", () => {
    const parsed = readSelfUpdateStatus({
      canApply: true,
      autoUpdateActive: true,
      phase: "restarting",
      currentVersion: "0.7.1",
      targetVersion: "0.7.2",
      signatureVerified: true,
      restarting: true,
    });
    expect(parsed.canApply).toBe(true);
    expect(parsed.autoUpdateActive).toBe(true);
    expect(parsed.phase).toBe("restarting");
    expect(parsed.targetVersion).toBe("0.7.2");
    expect(parsed.restarting).toBe(true);
    expect(parsed.rolledBack).toBe(false);
  });

  it("rejects malformed or unknown phases", () => {
    expect(() => readSelfUpdateStatus(null)).toThrow();
    expect(() =>
      readSelfUpdateStatus({
        canApply: true,
        autoUpdateActive: false,
        phase: "invalid-phase",
        currentVersion: "0.7.1",
      }),
    ).toThrow();
  });

  it("classifies stamped and fallback development build versions accurately", () => {
    expect(isDevBuildVersion("0.0.0-core.1")).toBe(true);
    expect(isDevBuildVersion("0.7.6-dev+2011276")).toBe(true);
    expect(isDevBuildVersion("v0.7.6-dev+2011276")).toBe(true);
    expect(isDevBuildVersion("0.7.6")).toBe(false);
    expect(isDevBuildVersion("0.7.7-rc.1")).toBe(false);
  });
});
