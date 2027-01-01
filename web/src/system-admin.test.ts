import {
  backupDisclosure,
  validBackupReview,
} from "./components/SystemBackupRestoreModal";
import { describe, expect, it, vi } from "vitest";
import { CoreError } from "./core";
import {
  downloadSystemBackup,
  validNewBackupPassphrase,
  formatBackupAge,
  parseAttachmentFilename,
  restoreSystemBackupFile,
  verifySystemBackupFile,
} from "./system-admin";

describe("system-admin portable backup helpers", () => {
  it("rejects unsuccessful archive results even with HTTP 200", async () => {
    const rawFetch = vi.fn(async () =>
      Response.json({ valid: false, restored: false }),
    );
    const core = { rawFetch };
    const file = new Blob(["fixture"]);
    await expect(verifySystemBackupFile(core, file, "test")).rejects.toThrow();
    rawFetch.mockImplementationOnce(async () =>
      Response.json({ valid: true, archiveSha256: digest }),
    );
    const verified = await verifySystemBackupFile(core, file, "test");
    await expect(
      restoreSystemBackupFile(core, file, "test", { verified }),
    ).rejects.toThrow();
  });

  it.each([
    ["JSON error", "application/json", "", "{}", "2"],
    [
      "empty archive",
      "application/gzip",
      "fased-backup/1-zero-secrets",
      "",
      "0",
    ],
    [
      "partial archive",
      "application/gzip",
      "fased-backup/1-zero-secrets",
      "abc",
      "4",
    ],
    ["wrong mode", "application/octet-stream", "fased-backup/2", "abc", "3"],
  ])(
    "rejects a successful response containing a %s",
    async (_, type, format, body, length) => {
      const rawFetch = async () =>
        new Response(body, {
          headers: {
            "Content-Type": type,
            "Content-Length": length,
            "X-Fased-Backup-Format": format,
          },
        });
      const core = { rawFetch };
      await expect(
        downloadSystemBackup(core, { mode: "zero_secrets" }),
      ).rejects.toThrow("Invalid backup download");
    },
  );

  it.each(["full", "zero_secrets"] as const)(
    "only hands complete %s archive responses to the browser",
    async (mode) => {
      const full = mode === "full";
      const options = full
        ? {
            mode: "full" as const,
            passphrase: "synthetic pass",
            includeCustody: false,
          }
        : { mode: "zero_secrets" as const };
      const click = vi.fn();
      const remove = vi.fn();
      const revoke = vi.spyOn(URL, "revokeObjectURL");
      vi.stubGlobal("document", {
        body: { appendChild: vi.fn() },
        createElement: () => ({ click, remove }),
      });
      vi.stubGlobal("window", { setTimeout: (fn: () => void) => fn() });
      const download = (
        headers: Record<string, string>,
        body: BodyInit = "abc",
      ) =>
        downloadSystemBackup(
          {
            rawFetch: async () =>
              new Response(body, {
                headers: {
                  "Content-Type": full
                    ? "application/octet-stream"
                    : "application/gzip",
                  "X-Fased-Backup-Format": full
                    ? "fased-backup/2"
                    : "fased-backup/1-zero-secrets",
                  ...headers,
                },
              }),
          },
          options,
        );
      const archive = "X-Fased-Archive-Bytes";
      const length = "Content-Length";
      const encoded = { "Content-Encoding": "gzip" };
      try {
        const invalid: Record<string, string>[] = [
          {},
          { [length]: "3e0" },
          { [length]: "3", ...encoded },
          { [length]: "4", "Content-Encoding": "identity" },
          { [archive]: "4", ...encoded },
          { [archive]: "3", [length]: "4" },
          { [archive]: "4", [length]: "3" },
          ...["", "0", "03", "3.0", "+3", "3, 3", "-3"].map((value) => ({
            [archive]: value,
            [length]: "3",
          })),
        ];
        for (const headers of invalid)
          await expect
            .soft(download(headers))
            .rejects.toThrow("Invalid backup download");
        await expect(
          download(
            { [archive]: "3" },
            new ReadableStream({
              start(c) {
                c.enqueue(new Uint8Array([1]));
                c.error(new Error("interrupted"));
              },
            }),
          ),
        ).rejects.toThrow("interrupted");
        expect(click).not.toHaveBeenCalled();
        const valid: Record<string, string>[] = [
          { [length]: "3" },
          { [archive]: "3" },
          { [archive]: "3", [length]: "3" },
          { [archive]: "3", [length]: "23", ...encoded },
        ];
        for (const headers of valid)
          await expect(download(headers)).resolves.toMatchObject({ bytes: 3 });
        expect(click).toHaveBeenCalledTimes(4);
        click.mockImplementationOnce(() => {
          throw new Error("browser refused download");
        });
        await expect(download({ [archive]: "3" })).rejects.toThrow(
          "browser refused download",
        );
        expect(remove).toHaveBeenCalledTimes(5);
        expect(revoke).toHaveBeenCalledTimes(5);
      } finally {
        revoke.mockRestore();
        vi.unstubAllGlobals();
      }
    },
  );

  it("sends step-up only in the full export header and keeps zero-secret requests separate", async () => {
    const rawFetch = vi.fn(async (_route: string, _init?: RequestInit) =>
      Response.json({ error: "fixture" }, { status: 400 }),
    );
    const core = { rawFetch };
    await expect(
      downloadSystemBackup(core, {
        mode: "full",
        passphrase: "fixture",
        includeCustody: true,
        stepUpToken: "proof",
      }),
    ).rejects.toThrow("fixture");
    await expect(
      downloadSystemBackup(core, { mode: "zero_secrets" }),
    ).rejects.toThrow("fixture");
    const [full, plain] = rawFetch.mock.calls.map(([, init]) => init!);
    expect(new Headers(full.headers).get("X-Fased-Step-Up")).toBe("proof");
    expect(JSON.parse(String(full.body))).toEqual({
      mode: "full",
      passphrase: "fixture",
      includeCustody: true,
      includeMarketData: false,
      excludeVaultKeys: false,
    });
    expect(new Headers(plain.headers).has("X-Fased-Step-Up")).toBe(false);
    expect(JSON.parse(String(plain.body))).toEqual({
      mode: "zero_secrets",
      includeMarketData: false,
    });
  });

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
      verifySystemBackupFile({ rawFetch }, blob, "wrong-pass-123", "claim-abc"),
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
      if (_route.endsWith("verify"))
        return Response.json({ valid: true, archiveSha256: digest });
      expect(hdrs["X-Fased-Step-Up"]).toBe("step-tok-123");
      expect(hdrs["X-Fased-Archive-SHA256"]).toBe(digest);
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
      { rawFetch },
      blob,
      "valid-recovery-key",
      {
        stepUpToken: "step-tok-123",
        verified: await verifySystemBackupFile(
          { rawFetch },
          blob,
          "valid-recovery-key",
        ),
      },
    );
    expect(res.restored).toBe(true);
    expect(res.appDeksResealed).toBe(8);
  });
});

it("keeps the exact Unicode passphrase through creation, verify and apply at Core's 16 KiB JSON limit", async () => {
  const options = {
    mode: "full" as const,
    includeMarketData: false,
    includeCustody: true,
    excludeVaultKeys: false,
  };
  const prefix = ' 🔑e\u0301密钥"\\\t '.repeat(200);
  const size = new TextEncoder().encode(
    JSON.stringify({ ...options, passphrase: prefix }),
  ).length;
  const passphrase = prefix + " ".repeat(16384 - size);
  const file = new Blob(["synthetic"]);
  const rawFetch = vi.fn(async (route: string, init?: RequestInit) => {
    if (route === "system/backup") {
      const json = String(init?.body);
      expect(new TextEncoder().encode(json).length).toBe(16384);
      expect(JSON.parse(json).passphrase === passphrase).toBe(true);
      return Response.json({ code: "synthetic" }, { status: 400 });
    }
    const encoded = new Headers(init?.headers).get(
      "X-Fased-Backup-Passphrase-B64",
    );
    expect(encoded === Buffer.from(passphrase, "utf8").toString("base64")).toBe(
      true,
    );
    return Response.json(
      route.endsWith("verify")
        ? { valid: true, archiveSha256: digest }
        : { restored: true },
    );
  });
  const core = { rawFetch };
  await expect(
    downloadSystemBackup(core, { ...options, passphrase }),
  ).rejects.toThrow(CoreError);
  const verified = await verifySystemBackupFile(core, file, passphrase);
  await restoreSystemBackupFile(core, file, passphrase, { verified });
  await expect(
    downloadSystemBackup(core, { ...options, passphrase: passphrase + "x" }),
  ).rejects.toThrow("Backup request is too large. Use a shorter passphrase.");
  expect(rawFetch).toHaveBeenCalledTimes(3);
});

it("preserves Unicode and significant whitespace through fetch headers for verify and apply", async () => {
  const file = Object.assign(new Blob(["fixture"]), { name: "家.fasedbackup" });
  for (const pass of [
    "密钥 café 🔑 тест",
    "  spaces matter  ",
    "line\nbreak 123",
  ]) {
    const rawFetch = vi.fn(async (route: string, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      expect(headers.has("X-Fased-Backup-Passphrase")).toBe(false);
      const bytes = Uint8Array.from(
        atob(headers.get("X-Fased-Backup-Passphrase-B64") ?? ""),
        (c) => c.charCodeAt(0),
      );
      expect(new TextDecoder().decode(bytes)).toBe(pass);
      expect(init?.body).toBe(file);
      return Response.json(
        route.endsWith("verify")
          ? { valid: true, archiveSha256: digest }
          : { restored: true },
      );
    });
    const verified = await verifySystemBackupFile({ rawFetch }, file, pass);
    await restoreSystemBackupFile({ rawFetch }, file, pass, { verified });
    expect(rawFetch).toHaveBeenCalledTimes(2);
  }
});

it("counts Unicode code points for new archive credentials", () => {
  expect(validNewBackupPassphrase("🔑".repeat(11))).toBe(false);
  expect(validNewBackupPassphrase("🔑".repeat(12))).toBe(true);
  expect(validNewBackupPassphrase(" ".repeat(12))).toBe(false);
  expect(validNewBackupPassphrase(" 密钥abcdefghi")).toBe(true);
});

const digest = "ac".repeat(32);
it.each([
  undefined,
  "",
  "A".repeat(64),
  "a".repeat(63),
  "0".repeat(65),
  ["a".repeat(64)],
])("rejects unbound verify reply %j", async (archiveSha256) => {
  const rawFetch = vi.fn(async () =>
    Response.json({ valid: true, archiveSha256 }),
  );
  await expect(
    verifySystemBackupFile({ rawFetch }, new Blob(["a"]), "test"),
  ).rejects.toThrow();
});
it("binds verification to one File, refuses copied receipts and consumes an interrupted apply", async () => {
  const file = new File(["alpha"], "备份.fasedbackup", { lastModified: 1 });
  const other = new File(["bravo"], file.name, { lastModified: 1 });
  const rawFetch = vi.fn(async (route: string, init?: RequestInit) => {
    if (route.endsWith("verify"))
      return Response.json({ valid: true, archiveSha256: digest });
    expect(init?.body).toBe(file);
    expect(new Headers(init?.headers).get("X-Fased-Archive-SHA256")).toBe(
      digest,
    );
    throw new TypeError("connection interrupted");
  });
  const core = { rawFetch };
  const verified = await verifySystemBackupFile(core, file, "密钥");
  await expect(
    restoreSystemBackupFile(core, other, "密钥", { verified }),
  ).rejects.toThrow();
  await expect(
    restoreSystemBackupFile(core, file, "密钥", {
      verified: JSON.parse(JSON.stringify(verified)),
    }),
  ).rejects.toThrow();
  expect(rawFetch).toHaveBeenCalledTimes(1);
  await expect(
    restoreSystemBackupFile(core, file, "密钥", { verified }),
  ).rejects.toThrow("connection interrupted");
  await expect(
    restoreSystemBackupFile(core, file, "密钥", { verified }),
  ).rejects.toThrow();
  expect(rawFetch).toHaveBeenCalledTimes(2);
});
it("rejects empty, oversized and invalid Unicode inputs before upload", async () => {
  const rawFetch = vi.fn(async () =>
    Response.json({ valid: true, archiveSha256: digest }),
  );
  const tooLarge = Object.defineProperty(new Blob(["x"]), "size", {
    value: 4160 * 1024 * 1024 + 1,
  });
  for (const blob of [new Blob(), tooLarge])
    await expect(
      verifySystemBackupFile({ rawFetch }, blob, "test"),
    ).rejects.toThrow();
  await expect(
    verifySystemBackupFile({ rawFetch }, new Blob(["x"]), "\ud800"),
  ).rejects.toThrow();
  expect(rawFetch).not.toHaveBeenCalled();
});

it("continues only an owner challenge, then consumes the verification on archive mismatch", async () => {
  const file = new File(["alpha"], "test.fasedbackup");
  const rawFetch = vi.fn(async (route: string, init?: RequestInit) => {
    if (route.endsWith("verify"))
      return Response.json({ valid: true, archiveSha256: digest });
    const headers = new Headers(init?.headers);
    expect(headers.get("X-Fased-Archive-SHA256")).toBe(digest);
    return headers.has("X-Fased-Step-Up")
      ? Response.json({ code: "archive_mismatch" }, { status: 409 })
      : Response.json({ code: "step_up_required" }, { status: 403 });
  });
  const core = { rawFetch };
  const verified = await verifySystemBackupFile(core, file, "test");
  const apply = (stepUpToken?: string) =>
    restoreSystemBackupFile(core, file, "test", { verified, stepUpToken });
  await expect(apply()).rejects.toMatchObject({ code: "step_up_required" });
  await expect(apply("token")).rejects.toMatchObject({
    code: "archive_mismatch",
  });
  await expect(apply("token")).rejects.toThrow("Verify this backup again.");
  expect(rawFetch).toHaveBeenCalledTimes(3);
});

it("allows the exact upload limit and sends at most one apply per verification", async () => {
  const file = Object.defineProperty(new Blob(["x"]), "size", {
    value: 4160 * 1024 * 1024,
  });
  const rawFetch = vi.fn(async (route: string) =>
    Response.json(
      route.endsWith("verify")
        ? { valid: true, archiveSha256: digest }
        : { restored: true },
    ),
  );
  const core = { rawFetch };
  const verified = await verifySystemBackupFile(core, file, "test", "claim");
  await expect(
    restoreSystemBackupFile(core, file, "test", {
      verified,
      claimCode: "other",
    }),
  ).rejects.toThrow();
  const apply = () =>
    restoreSystemBackupFile(core, file, "test", {
      verified,
      claimCode: "claim",
    });
  const outcomes = await Promise.allSettled([apply(), apply()]);
  expect(outcomes.map((o) => o.status)).toEqual(["fulfilled", "rejected"]);
  expect(rawFetch).toHaveBeenCalledTimes(2);
});

it("refuses a review digest changed after verification even if only the final digit differs", async () => {
  const file = new File(["archive"], "restore.fasedbackup");
  const rawFetch = vi.fn(async () =>
    Response.json({ valid: true, archiveSha256: digest }),
  );
  const core = { rawFetch };
  const verified = await verifySystemBackupFile(core, file, "test");
  expect(verified.archiveSha256).toBe(digest);
  verified.archiveSha256 = digest.slice(0, -1) + "0";
  await expect(
    restoreSystemBackupFile(core, file, "test", { verified }),
  ).rejects.toThrow("Verify this backup again.");
  expect(rawFetch).toHaveBeenCalledTimes(1);
});

describe("restore review inventory", () => {
  const executorWarning =
    "Keep the old executor offline. Restored automation stays paused. Check open orders and pending work before reactivating automation.";
  const signerWarning =
    "The restored signer is frozen and live mainnet trading is disabled.";
  const rootWarning =
    "This backup retains an HD root that can recreate vault keys. Treat it as a full secret backup.";
  const excludedWarning =
    "Cold Vault private keys were excluded from this backup; restore them from offline seed phrases if needed.";
  const meta = {
    solanaWallets: 2,
    evmWallets: 0,
    hyperliquidKeys: 0,
    vaultWallets: 1,
    hdRoots: 1,
  };
  const legacy = {
    valid: true,
    archiveSha256: digest,
    format: "fased-backup/2",
    mode: "full",
    version: "test",
    createdAt: 123,
    custodyIncluded: true,
    custodyMeta: meta,
    hasAiVault: false,
    appDekCount: 1,
    databaseCount: 2,
    fileCount: 2,
    files: ["core.sqlite", "signer-vault/custody.sqlite"],
    warnings: [rootWarning],
  };
  it("accepts explicit and omitted false flags and genuine filtered inventories", () => {
    expect(validBackupReview(legacy)).toBe(true);
    expect(
      validBackupReview({
        ...legacy,
        vaultKeysExcluded: false,
        custodyMeta: { ...meta, vaultKeysExcluded: false },
      }),
    ).toBe(true);
    const filtered = {
      ...legacy,
      vaultKeysExcluded: true,
      custodyMeta: { ...meta, vaultKeysExcluded: true },
    };
    expect(validBackupReview(filtered)).toBe(false);
    expect(validBackupReview({ ...filtered, warnings: [] })).toBe(false);
    expect(
      validBackupReview({ ...filtered, warnings: [excludedWarning] }),
    ).toBe(true);
    expect(validBackupReview({ ...legacy, warnings: [excludedWarning] })).toBe(
      false,
    );
  });
  it("shows one no-custody warning even if Core omitted or repeated it", () => {
    const warning = "This backup does not include the custody wallet vault.";
    for (const warnings of [
      undefined,
      [],
      [warning],
      [warning, "Other", warning],
      [warning, executorWarning, executorWarning],
    ]) {
      const review = {
        ...legacy,
        custodyIncluded: false,
        custodyMeta: undefined,
        files: ["core.sqlite"],
        fileCount: 1,
        databaseCount: 1,
        warnings,
      };
      expect(validBackupReview(review)).toBe(true);
      expect(backupDisclosure(review)).toEqual({
        label: null,
        warnings: warnings?.includes("Other")
          ? [warning, "Other", executorWarning]
          : [warning, executorWarning],
      });
    }
  });
  it("distinguishes legacy mixed HD vaults from fully included and excluded keys", () => {
    const additional =
      "Vault private key records were excluded. Keep separate recovery material for wallets outside the retained HD root.";
    expect(validBackupReview({ ...legacy, warnings: [additional] })).toBe(
      false,
    );
    for (const key of ["hdRoots", "vaultWallets", "solanaWallets"]) {
      expect(
        validBackupReview({
          ...legacy,
          custodyMeta: { ...meta, [key]: 0, evmWallets: 1 },
        }),
      ).toBe(false);
    }
    for (const warnings of [[rootWarning], [rootWarning, additional]]) {
      const review = { ...legacy, warnings };
      expect(validBackupReview(review)).toBe(true);
      expect(backupDisclosure(review)).toEqual({
        label: "Some keys excluded",
        warnings: [
          rootWarning,
          additional,
          "Keep this archive. Until the missing keys are recovered, you cannot create another wallet backup.",
          executorWarning,
          signerWarning,
        ],
      });
    }
    expect(backupDisclosure({ ...legacy, warnings: [] }).label).toBe(
      "Not excluded",
    );
    expect(
      backupDisclosure({
        ...legacy,
        vaultKeysExcluded: true,
        custodyMeta: { ...meta, vaultKeysExcluded: true },
        warnings: [excludedWarning],
      }).label,
    ).toBe("Excluded");
  });
  it("warns before reactivating restored automation even without server warnings", () => {
    for (const warnings of [
      undefined,
      [],
      [executorWarning, signerWarning],
      [executorWarning, signerWarning, executorWarning, signerWarning],
    ]) {
      const review = { ...legacy, warnings };
      expect(validBackupReview(review)).toBe(true);
      expect(backupDisclosure(review).warnings).toEqual([
        executorWarning,
        signerWarning,
      ]);
    }
  });
  it("validates Lighter keys and vault totals while allowing legacy omitted zeroes", () => {
    for (const lighterKeys of [undefined, 0, 2]) {
      expect(
        validBackupReview({ ...legacy, custodyMeta: { ...meta, lighterKeys } }),
      ).toBe(true);
    }
    for (const patch of [
      { lighterKeys: null },
      { lighterKeys: -1 },
      { lighterKeys: 1.5 },
      { lighterKeys: "3" },
      { vaultWallets: 3 },
    ]) {
      expect(
        validBackupReview({
          ...legacy,
          custodyMeta: { ...meta, ...patch },
        } as typeof legacy),
      ).toBe(false);
    }
  });
  it("rejects partial and malformed evidence before offering restore", () => {
    for (const patch of [
      { custodyMeta: undefined },
      { custodyIncluded: false },
      { vaultKeysExcluded: true },
      { vaultKeysExcluded: "false" },
      { warnings: "message" },
      { warnings: [{}] },
      { warnings: null },
      { files: ["core.sqlite"] },
      { fileCount: 3 },
      { databaseCount: 1 },
      { files: [...legacy.files, "core.sqlite"], fileCount: 3 },
      { databaseCount: -1 },
      { custodyMeta: { ...meta, hdRoots: undefined } },
      { custodyMeta: { ...meta, vaultKeysExcluded: true } },
    ])
      expect(validBackupReview({ ...legacy, ...patch } as typeof legacy)).toBe(
        false,
      );
  });
});

it("revokes a pending owner challenge before a late token can authorize restore", async () => {
  const file = new File(["archive"], "restore.fasedbackup");
  const review = new AbortController();
  const rawFetch = vi.fn(async (route: string) =>
    route.endsWith("verify")
      ? Response.json({ valid: true, archiveSha256: digest })
      : Response.json({ code: "step_up_required" }, { status: 403 }),
  );
  const core = { rawFetch };
  const verified = await verifySystemBackupFile(
    core,
    file,
    "test",
    undefined,
    review.signal,
  );
  await expect(
    restoreSystemBackupFile(core, file, "test", { verified }),
  ).rejects.toMatchObject({ code: "step_up_required" });
  review.abort();
  await expect(
    restoreSystemBackupFile(core, file, "test", {
      verified,
      stepUpToken: "late",
    }),
  ).rejects.toThrow();
  expect(rawFetch).toHaveBeenCalledTimes(2);
});

it("aborts superseded verification and discards a late successful receipt", async () => {
  const review = new AbortController();
  const rawFetch = vi.fn(async (_route: string, init?: RequestInit) => {
    review.abort();
    expect(init?.signal?.aborted).toBe(true);
    return Response.json({ valid: true, archiveSha256: digest });
  });
  await expect(
    verifySystemBackupFile(
      { rawFetch },
      new Blob(["test"]),
      "test",
      undefined,
      review.signal,
    ),
  ).rejects.toMatchObject({ name: "AbortError" });
  expect(rawFetch).toHaveBeenCalledTimes(1);
});

it("keeps the verified archive on its original Core even with a shared transport", async () => {
  const file = new Blob(["fixture"]);
  const rawFetch = vi.fn(async (route: string) =>
    Response.json(
      route.endsWith("verify")
        ? { valid: true, archiveSha256: digest }
        : { restored: true },
    ),
  );
  const first = { instanceId: "first", rawFetch };
  const second = { instanceId: "second", rawFetch };
  const verified = await verifySystemBackupFile(first, file, "test");
  await expect(
    restoreSystemBackupFile(second, file, "test", { verified }),
  ).rejects.toThrow("Verify this backup again.");
  expect(rawFetch).toHaveBeenCalledTimes(1);
});

it("does not save a stale backup response or start a download after owner approval is revoked", async () => {
  const owner = new AbortController();
  const rawFetch = vi.fn(async () => {
    owner.abort();
    return new Response(new Blob(["archive"]), {
      headers: {
        "Content-Type": "application/octet-stream",
        "X-Fased-Backup-Format": "fased-backup/2",
      },
    });
  });
  const run = () =>
    downloadSystemBackup(
      { rawFetch },
      { mode: "full", passphrase: "fixture-test", includeCustody: true },
      owner.signal,
    );
  await expect(run()).rejects.toMatchObject({ name: "AbortError" });
  await expect(run()).rejects.toMatchObject({ name: "AbortError" });
  expect(rawFetch).toHaveBeenCalledTimes(1);
});

it("rejects a previous login's review even before the next render on the same Core", async () => {
  let epoch = 1;
  const file = new Blob(["archive"]);
  const rawFetch = vi.fn(async (route: string) =>
    Response.json(
      route.endsWith("verify")
        ? { valid: true, archiveSha256: digest }
        : { restored: true },
    ),
  );
  const core = {
    instanceId: "same",
    request: { sessionEpoch: () => epoch },
    rawFetch,
  };
  const verified = await verifySystemBackupFile(core, file, "test");
  epoch++;
  await expect(
    restoreSystemBackupFile(core, file, "test", {
      verified,
      stepUpToken: "late",
    }),
  ).rejects.toThrow();
  expect(rawFetch).toHaveBeenCalledTimes(1);
});
it.each(["verify", "apply"])(
  "ignores %s success after login changes in flight",
  async (phase) => {
    let epoch = 1;
    const file = new Blob(["archive"]);
    const rawFetch = vi.fn(async (route: string) => {
      const verify = route.endsWith("verify");
      if (verify === (phase === "verify")) epoch++;
      return Response.json(
        verify ? { valid: true, archiveSha256: digest } : { restored: true },
      );
    });
    const core = {
      instanceId: "same",
      request: { sessionEpoch: () => epoch },
      rawFetch,
    };
    const check = verifySystemBackupFile(core, file, "test");
    if (phase === "verify") await expect(check).rejects.toThrow();
    else
      await expect(
        restoreSystemBackupFile(core, file, "test", { verified: await check }),
      ).rejects.toThrow();
  },
);
it("does not open owner confirmation for a previous login's challenge", async () => {
  let epoch = 1;
  const file = new Blob(["archive"]);
  const rawFetch = vi.fn(async (route: string) => {
    if (route.endsWith("verify"))
      return Response.json({ valid: true, archiveSha256: digest });
    epoch++;
    return Response.json({ code: "step_up_required" }, { status: 403 });
  });
  const core = {
    instanceId: "same",
    request: { sessionEpoch: () => epoch },
    rawFetch,
  };
  const verified = await verifySystemBackupFile(core, file, "test");
  await expect(
    restoreSystemBackupFile(core, file, "test", { verified }),
  ).rejects.toThrow("Restore outcome unknown");
  await expect(
    restoreSystemBackupFile(core, file, "test", {
      verified,
      stepUpToken: "late",
    }),
  ).rejects.toThrow("Verify this backup again.");
  expect(rawFetch).toHaveBeenCalledTimes(2);
});

it("streams native selections without passing a File to WebKit", async () => {
  const { selectNativeArchive } = await import("./system-admin");
  const rawFetch = vi.fn(async (route: string, init?: RequestInit) => {
    if (route === "installation/backup-file")
      return Response.json({
        name: "test.fasedbackup",
        size: 2500000000,
        selection: "picked",
      });
    expect(init?.body).toBeNull();
    const headers = new Headers(init?.headers);
    expect(headers.get("X-Fased-Archive-Selection")).toBe("picked");
    if (route === "system/restore/verify")
      return Response.json({ valid: true, archiveSha256: "a".repeat(64) });
    expect(headers.get("X-Fased-Archive-SHA256")).toBe("a".repeat(64));
    return Response.json({ restored: true });
  });
  const core = { rawFetch };
  const file = await selectNativeArchive(core);
  const verified = await verifySystemBackupFile(core, file!, "synthetic");
  await restoreSystemBackupFile(core, file!, "synthetic", { verified });
  expect(rawFetch).toHaveBeenCalledTimes(3);
});

it("requires a complete native encrypted save receipt without a WebKit download", async () => {
  vi.stubGlobal("location", new URL("wails://wails"));
  try {
    const saved = {
      filename: "test.fasedbackup",
      bytes: 2298024094,
      sha256: "a".repeat(64),
    };
    const rawFetch = vi.fn(async (_: string, init?: RequestInit) => {
      expect(new Headers(init?.headers).get("X-Fased-Native-Save")).toBe("1");
      return Response.json(saved);
    });
    const save = () =>
      downloadSystemBackup(
        { rawFetch },
        { mode: "full", passphrase: "test fixture", includeCustody: false },
      );
    await expect(save()).resolves.toEqual({
      filename: saved.filename,
      bytes: saved.bytes,
    });
    for (const invalid of [
      { bytes: 0 },
      { sha256: "" },
      { filename: "../test.fasedbackup" },
    ]) {
      rawFetch.mockResolvedValueOnce(Response.json({ ...saved, ...invalid }));
      await expect(save()).rejects.toThrow("Invalid backup download");
    }
  } finally {
    vi.unstubAllGlobals();
  }
});
