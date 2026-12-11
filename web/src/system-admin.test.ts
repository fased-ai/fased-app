import { describe, expect, it, vi } from "vitest";
import { CoreError } from "./core";
import {
  formatBackupAge,
  parseAttachmentFilename,
  restoreSystemBackupFile,
  verifySystemBackupFile,
} from "./system-admin";

describe("system-admin portable backup helpers", () => {
  it("parses Content-Disposition attachment filenames cleanly", () => {
    expect(
      parseAttachmentFilename(
        'attachment; filename="fased-backup-20261211-010203.fasedbackup"',
        "fallback.fasedbackup",
      ),
    ).toBe("fased-backup-20261211-010203.fasedbackup");
    expect(parseAttachmentFilename(null, "fallback.fasedbackup")).toBe(
      "fallback.fasedbackup",
    );
  });

  it("formats backup freshness ages accurately", () => {
    const now = 1_700_000_000_000;
    expect(formatBackupAge(undefined, now)).toBe("");
    expect(formatBackupAge(now - 20_000, now)).toBe("< 1m");
    expect(formatBackupAge(now - 5 * 60_000, now)).toBe("5m");
    expect(formatBackupAge(now - 6 * 3_600_000, now)).toBe("6h");
    expect(formatBackupAge(now - 5 * 86_400_000, now)).toBe("5d");
  });

  it("streams restore verify uploads with passphrase + claim code headers and surfaces CoreError codes", async () => {
    const rawFetch = vi.fn(async (_route: string, init?: RequestInit) => {
      const hdrs = init?.headers as Record<string, string>;
      expect(hdrs["Content-Type"]).toBe("application/octet-stream");
      expect(hdrs["X-Fased-Backup-Passphrase"]).toBe("wrong-pass-123");
      expect(hdrs["X-Fased-Claim-Code"]).toBe("claim-abc");
      return new Response(
        JSON.stringify({
          error: "incorrect backup passphrase",
          code: "invalid_passphrase",
        }),
        { status: 400, headers: { "Content-Type": "application/json" } },
      );
    });

    const blob = new Blob([new Uint8Array([1, 2, 3, 4])]);
    await expect(
      verifySystemBackupFile(
        { request: vi.fn(), rawFetch },
        blob,
        "wrong-pass-123",
        "claim-abc",
      ),
    ).rejects.toSatisfy(
      (err: unknown) =>
        err instanceof CoreError &&
        err.status === 400 &&
        err.code === "invalid_passphrase",
    );
  });

  it("forwards X-Fased-Step-Up on authenticated restore requests", async () => {
    const rawFetch = vi.fn(async (_route: string, init?: RequestInit) => {
      const hdrs = init?.headers as Record<string, string>;
      expect(hdrs["X-Fased-Step-Up"]).toBe("step-tok-123");
      return new Response(
        JSON.stringify({
          restored: true,
          format: "fased-backup/2",
          version: "0.7.6",
          fileCount: 12,
          appDeksResealed: 8,
          custodyRestored: true,
          reloadRequired: true,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    });

    const blob = new Blob([new Uint8Array([1, 2, 3, 4])]);
    const res = await restoreSystemBackupFile(
      { request: vi.fn(), rawFetch },
      blob,
      "valid-recovery-key",
      { stepUpToken: "step-tok-123" },
    );
    expect(res.restored).toBe(true);
    expect(res.appDeksResealed).toBe(8);
  });
});
