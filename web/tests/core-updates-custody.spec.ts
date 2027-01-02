import { openOwnerSetup } from "../../scripts/fixture-owner-setup.mjs";
import { expect, test } from "@playwright/test";
import { spawn, type ChildProcess } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { once } from "node:events";
import { createHash, randomBytes } from "node:crypto";
import {
  installCoreFixture,
  captureScreenshot,
  choosePasswordSignIn,
  revealControl,
  openUpdateSettings,
  exec,
  binary,
  fixturePassword,
  ownedFixtureOrigins,
  dir,
  url,
  output,
  start,
  stop,
  privateCLI,
} from "./helpers/core-fixture.ts";

installCoreFixture();

test("Updates keeps manual and automatic preferences without activating releases", async ({
  page,
}) => {
  await page.goto(url);
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await revealControl(page, page.getByLabel("Create owner password"), "");
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page.getByRole("button", { name: "Claim workspace" }).click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  const login = spawn(binary, ["login", "--data-dir", dir, "--password-stdin"]);
  login.stdin!.end(fixturePassword + "\n");
  expect((await once(login, "exit"))[0]).toBe(0);
  // Local preferences must stay usable while the external release feed stalls.
  let resume!: () => void;
  const held = new Promise<void>((resolve) => {
    resume = resolve;
  });
  const feed = "**/api/v1/updates/desktop-release";
  await page.route(feed, async (route) => {
    await held;
    await route.fulfill({ status: 502, json: { error: "Feed offline" } });
  });
  const pending = page.waitForRequest(feed);
  const panel = page.getByRole("region", { name: "Updates", exact: true });
  try {
    await page.goto(url + "/#settings/updates");
    await pending;
    await expect(panel.getByLabel("Update mode")).toHaveValue("automatic");
  } finally {
    resume();
  }
  await expect(
    panel.getByRole("button", { name: "Check for updates", exact: true }),
  ).toBeVisible();
  await expect(page.getByLabel("Pinned sequence", { exact: true })).toHaveCount(
    0,
  );
  await expect(
    page.getByLabel("Manifest SHA-256", { exact: true }),
  ).toHaveCount(0);
  await panel.getByLabel("Update mode").selectOption("manual");
  await expect
    .poll(
      async () => (await privateCLI(["updates", "preferences"])).policy.mode,
    )
    .toBe("manual");
  await panel.getByLabel("Update mode").selectOption("automatic");
  await expect
    .poll(
      async () => (await privateCLI(["updates", "preferences"])).policy.mode,
    )
    .toBe("automatic");
  await panel.getByText("Schedule and version", { exact: true }).click();
  await panel.getByLabel("Maintenance window", { exact: true }).check();
  await expect
    .poll(
      async () =>
        (await privateCLI(["updates", "preferences"])).policy.window?.start,
    )
    .toBe("02:00");
  const v = await privateCLI(["updates", "status"]);
  expect(v.readOnly).toBe(true);
  expect(v.walletSigner).toBe(false);
  // Release builds on a host without protected storage must never report a
  // healthy signer. Keep the ordinary protected-signer expectation strict.
  if (process.env.FASED_TEST_EXPECT_UNAVAILABLE_SIGNER === "1") {
    expect(v.state).toBe("unavailable");
    expect(v.signer?.state).toBe("unavailable");
    expect(v.signer?.locked).toBeNull();
    expect(v.guidance).toContainEqual(
      expect.objectContaining({ code: "signer-unavailable" }),
    );
  } else {
    expect(v.state).toBe("observed");
    expect(v.signer?.state).toBe("available");
    expect(v.signer?.locked).toBe(false);
  }
  expect(v.core?.phase).toBe("idle");
  await stop();
  await start();
  await page.goto(url + "/#settings/updates");
  await revealControl(
    page,
    page.getByLabel("Owner password", { exact: true }),
    "",
  );
  await page
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(panel.getByLabel("Update mode")).toHaveValue("automatic");
  await expect(panel).toContainText("Automatic installation is not active.");
  expect(
    (await privateCLI(["updates", "preferences"])).policy.window.start,
  ).toBe("02:00");
});

test("Updates checks read-only desktop release manifest when controller is unavailable", async ({
  page,
}) => {
  await page.goto(url);
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await revealControl(page, page.getByLabel("Create owner password"), "");
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page.getByRole("button", { name: "Claim workspace" }).click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();

  await page.route("**/api/v1/updates/desktop-release", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        installedVersion: "0.1.36",
        latestVersion: "0.1.37",
        releaseTag: "v0.1.37-desktop",
        releaseUrl:
          "https://github.com/fased-ai/fased-app/releases/tag/v0.1.37-desktop",
        updateAvailable: true,
        signed: false,
        manifestVerified: true,
        platform: "linux",
        arch: "amd64",
        assets: [
          {
            name: "fased-app-0.1.37-linux-amd64.AppImage",
            kind: "desktop",
            os: "linux",
            arch: "amd64",
            url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.37-desktop/fased-app-0.1.37-linux-amd64.AppImage",
            sha256: "b".repeat(64),
            bytes: 55_900_000,
          },
        ],
        checkedAt: 1795400000,
      }),
    });
  });

  await page.goto(url + "/#settings/updates");
  const panel = page.getByRole("region", { name: "Updates", exact: true });
  await expect(panel).toContainText("v0.1.37");
  await panel
    .getByRole("button", { name: "Check for updates", exact: true })
    .click();

  await expect(panel).toContainText("v0.1.37");
  await expect(panel).toContainText("Update available");
  await expect(
    panel.getByRole("button", { name: "Update now", exact: true }),
  ).toBeDisabled();
  await expect(
    panel.getByText("Unsigned installer", { exact: true }),
  ).toBeVisible();
  await expect(panel).toContainText("Manifest verified");
  await expect(
    panel.getByRole("list", { name: "Release downloads" }),
  ).toBeVisible();
  await expect(
    panel.getByRole("link", {
      name: "fased-app-0.1.37-linux-amd64.AppImage",
      exact: true,
    }),
  ).toHaveAttribute(
    "href",
    "https://github.com/fased-ai/fased-app/releases/download/v0.1.37-desktop/fased-app-0.1.37-linux-amd64.AppImage",
  );
  await expect(panel).toContainText("bbbbbbbbbbbb");
  await expect(
    panel.getByRole("link", { name: "Release notes", exact: true }),
  ).toHaveAttribute(
    "href",
    "https://github.com/fased-ai/fased-app/releases/tag/v0.1.37-desktop",
  );
});

test("update recovery view rejects unsupported or lost status without retaining a healthy observation (UI mock only)", async ({
  page,
}) => {
  await page.goto(url);
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await revealControl(page, page.getByLabel("Create owner password"), "");
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page.getByRole("button", { name: "Claim workspace" }).click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  let fail = false,
    unsupported = false;
  const observation = {
    version: 1,
    observedAt: new Date().toISOString(),
    readOnly: true,
    state: "recovery-required",
    core: { phase: "paused" },
    signer: {
      state: "available",
      locked: true,
      updateHeld: true,
      recoveryRequired: true,
    },
    guidance: [
      {
        code: "recovery-required",
        message: "Preserve keys, original records, counters and holds.",
        command:
          "fased-app custody updates inventory --disposable-fixture --prepare-host",
      },
    ],
    walletSigner: false,
    financialExecution: false,
    automaticUpdates: false,
  };
  await page.route("**/api/v1/updates/status", async (route) => {
    if (fail) return route.abort("failed");
    await route.fulfill({
      json: { ...observation, automaticUpdates: unsupported },
    });
  });
  await page.goto(url + "/#settings");
  await openUpdateSettings(page);
  const panel = page.getByRole("region", { name: "Updates & recovery" });
  await expect(
    panel.getByRole("heading", {
      name: "Recovery review required",
      exact: true,
    }),
  ).toBeVisible();
  await expect(panel.getByLabel("Owner inventory command")).toContainText(
    "custody updates inventory",
  );
  await expect(panel.getByText("Locked", { exact: true })).toBeVisible();
  await expect(panel.getByRole("button")).toHaveCount(1);
  await captureScreenshot(page, {
    path: `.evidence/p4-status/recovery-mock-${test.info().project.name}.png`,
    fullPage: true,
  });
  unsupported = true;
  await panel.getByRole("button", { name: "Refresh update status" }).click();
  await expect(panel.getByRole("alert")).toContainText(
    "Update status unavailable",
  );
  await expect(
    panel.getByText("Recovery review required", { exact: true }),
  ).toHaveCount(0);
  fail = true;
  await panel.getByRole("button", { name: "Refresh update status" }).click();
  await expect(panel.getByRole("alert")).toBeVisible();
  fail = false;
  unsupported = false;
  await panel.getByRole("button", { name: "Refresh update status" }).click();
  await expect(
    panel.getByRole("heading", {
      name: "Recovery review required",
      exact: true,
    }),
  ).toBeVisible();
});

test("Deferred Mining preserves existing links and disabled authority across core restart", async ({
  page,
  isMobile,
}) => {
  await stop();
  await start(false, "127.0.0.1:0", "local", true, ["--forbid-live-custody"]);
  await page.goto(url);
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await revealControl(page, page.getByLabel("Create owner password"), "");
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page.getByRole("button", { name: "Claim workspace" }).click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();
  const before = await (await page.request.get(`${url}/api/v1/health`)).json();
  const external: string[] = [];
  const mutations: string[] = [];
  page.on("request", (request) => {
    if (!ownedFixtureOrigins.has(new URL(request.url()).origin))
      external.push(request.url());
    if (
      !["GET", "HEAD"].includes(request.method()) &&
      !request.url().includes("/api/v1/stream/ticket") &&
      !request.url().includes("/api/v1/mining/preview")
    )
      mutations.push(request.url());
  });
  for (const route of ["asset", "loss", "satcoin"]) {
    await page.goto(`${url}/#terminals/${route}`);
    await expect(page).toHaveURL(/#mine$/);
    await expect(
      page.getByRole("region", { name: "Mine", exact: true }),
    ).toBeVisible();
    await expect(
      page.locator(
        ".terminal-workspace,.demo-chart,.session-rehearsal,.session-automatic",
      ),
    ).toHaveCount(0);
    await expect(
      page.getByRole("button", { name: "Execution unavailable" }),
    ).toHaveCount(0);
    await expect(page.locator("main")).not.toContainText(
      /Asset Mining|Loss Mining|district|arena/i,
    );
    if (isMobile)
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
  }
  expect(external).toEqual([]);
  expect(mutations).toEqual([]);
  await stop();
  await start(false, "127.0.0.1:0", "local", true, ["--forbid-live-custody"]);
  await page.goto(`${url}/#terminals/loss`);
  await revealControl(
    page,
    page.getByLabel("Owner password", { exact: true }),
    "",
  );
  await page
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page).toHaveURL(/#mine$/);
  await expect(
    page.getByRole("region", { name: "Mine", exact: true }),
  ).toBeVisible();
  await expect(
    page.locator(
      ".terminal-workspace,.demo-chart,.session-rehearsal,.session-automatic",
    ),
  ).toHaveCount(0);
  const after = await (await page.request.get(`${url}/api/v1/health`)).json();
  expect(after.instanceId).toBe(before.instanceId);
  expect(after.capabilities.walletSigner).toBe(false);
  expect(after.capabilities.financialExecution).toBe(false);
});

test("System encrypted portable backup, 24-word recovery key, verify, and onboarding restore dialog @protected-backup", async ({
  page,
}) => {
  await page.goto(url);
  const claim = JSON.parse(
    await readFile(join(dir, "claim-code.json"), "utf8"),
  );
  await openOwnerSetup(page, claim.code);
  await revealControl(page, page.getByLabel("Create owner password"), "");

  // 1. First-run unclaimed gate offers on-demand Restore from backup dialog cleanly.
  const gateRestoreBtn = page.getByTestId("core-gate-restore-btn");
  await expect(gateRestoreBtn).toBeVisible();
  await gateRestoreBtn.click();
  await expect(page.getByTestId("system-restore-modal-body")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("system-restore-modal-body")).toHaveCount(0);

  // Claim workspace and open Settings -> System (#settings/diagnostics).
  await page.getByLabel("Create owner password").fill(fixturePassword);
  await page.getByRole("button", { name: "Claim workspace" }).click();
  await expect(
    page.getByRole("button", { name: "Sign out", exact: true }),
  ).toBeVisible();

  await page.goto(url + "/#settings/diagnostics");
  await expect(page.getByTestId("system-backup-card")).toBeVisible();
  await expect(page.getByTestId("system-backup-freshness")).toContainText(
    "Never backed up",
  );

  const zeroDownload = page.waitForEvent("download");
  await page.getByTestId("system-download-zero-secrets-btn").click();
  const zero = await zeroDownload;
  expect(zero.suggestedFilename()).toMatch(/\.tar\.gz$/);
  const zeroPath = join(dir, "zero-secrets.tar.gz");
  await zero.saveAs(zeroPath);
  expect((await readFile(zeroPath)).subarray(0, 2)).toEqual(
    Buffer.from([0x1f, 0x8b]),
  );

  // 2. Open Encrypted Backup modal, generate 24-word recovery key, and download .fasedbackup.
  await page.getByTestId("system-download-backup-btn").click();
  await expect(page.getByTestId("system-backup-modal-form")).toBeVisible();
  await page.getByTestId("system-generate-recovery-key-btn").click();
  const keyBox = page.getByTestId("system-recovery-key-box");
  await expect(keyBox).toBeVisible();
  const wordItems = keyBox.locator(".sys-recovery-grid li");
  await expect(wordItems).toHaveCount(24);
  const words = (await wordItems.allInnerTexts()).map((txt) =>
    txt.replace(/^\d+\.\s*/, "").trim(),
  );
  const recoveryKey = words.join(" ");
  expect(words.length).toBe(24);

  await page.getByTestId("system-recovery-saved-checkbox").check();
  const downloadPromise = page.waitForEvent("download");
  await page.getByTestId("system-confirm-backup-btn").click();

  // Complete owner step-up dialog cleanly.
  const stepUpDialog = page.getByRole("dialog", {
    name: "Owner Confirmation",
  });
  await expect(stepUpDialog).toBeVisible({ timeout: 5000 });
  await stepUpDialog.getByLabel("Owner password").fill(fixturePassword);
  await stepUpDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  const download = await downloadPromise;
  expect(download.suggestedFilename()).toMatch(/\.fasedbackup$/);
  const savedBackupPath = join(dir, "e2e-verified.fasedbackup");
  await download.saveAs(savedBackupPath);

  // Freshness indicator updates to Last backup after encrypted backup completes.
  await expect(page.getByTestId("system-backup-freshness")).toContainText(
    "Last backup",
  );

  // 3. Open Restore Backup modal, upload .fasedbackup, and verify format + DB summary.
  await page.getByTestId("system-restore-backup-btn").click();
  await expect(page.getByTestId("system-restore-modal-body")).toBeVisible();
  await page
    .getByTestId("system-restore-file-input")
    .setInputFiles(savedBackupPath);
  await page.getByTestId("system-restore-passphrase-input").fill(recoveryKey);
  await page.getByTestId("system-verify-backup-btn").press("Enter");
  const verifySummary = page.getByTestId("system-restore-verify-summary");
  await expect(verifySummary).toBeVisible({ timeout: 15000 });
  await expect(verifySummary).toContainText("fased-backup/2");
  await expect(verifySummary).toContainText("EVM wallets");
  await expect(verifySummary).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(verifySummary.getByRole("button").first()).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(verifySummary).toHaveCount(0);
  await expect(page.getByTestId("system-restore-file-input")).toBeFocused();
});

for (const scenario of [
  "held feed",
  "completion",
  "disconnect",
  "restart",
  "close",
  "session change",
  "lost POST",
  "different request",
  "timeout",
] as const) {
  test("N4 Settings " + scenario, async ({ page }) => {
    await page.goto(url);
    const claim = JSON.parse(
      await readFile(join(dir, "claim-code.json"), "utf8"),
    );
    await openOwnerSetup(page, claim.code);
    await revealControl(page, page.getByLabel("Create owner password"), "");
    await page.getByLabel("Create owner password").fill(fixturePassword);
    await page.getByRole("button", { name: "Claim workspace" }).click();
    await expect(
      page.getByRole("button", { name: "Sign out", exact: true }),
    ).toBeVisible();
    const health = await (
      await page.request.get(url + "/api/v1/health")
    ).json();
    const latestVersion = "9.8.7";
    const base = {
      currentVersion: health.version,
      canApply: true,
      autoUpdateActive: false,
    };
    let posts = 0,
      feeds = 0,
      reads = 0,
      probes = 0,
      loads = 0;
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    await page.route("**/api/v1/updates/desktop-release", async (route) => {
      feeds++;
      if (scenario === "held feed") await held;
      await route.fulfill({
        json: {
          installedVersion: health.version,
          latestVersion,
          releaseTag: "v9.8.7",
          releaseUrl:
            "https://github.com/fased-ai/fased-app/releases/tag/v9.8.7",
          updateAvailable: true,
          signed: true,
          platform: "linux",
          arch: "amd64",
          assets: [],
          checkedAt: 1,
        },
      });
    });
    await page.route("**/api/v1/updates/apply", async (route) => {
      const post = route.request().method() === "POST";
      if (post) posts++;
      else reads++;
      if (scenario === "disconnect" && posts && !post && reads === 2)
        return route.abort();
      if (scenario === "lost POST" && post) return route.abort();
      let phase = "idle";
      if (scenario === "held feed") phase = reads === 1 ? "applying" : "error";
      else if (posts) {
        if (scenario === "completion") phase = post ? "applying" : "up_to_date";
        else if (scenario === "disconnect" || scenario === "different request")
          phase = post ? "applying" : "error";
        else phase = "restarting";
      }
      await route.fulfill({
        json: {
          ...base,
          requestId:
            scenario === "different request" && posts && !post
              ? "unrelated"
              : "original",
          phase,
          targetVersion:
            phase === "up_to_date" ? health.version : latestVersion,
          lastError: phase === "error" ? "Fixture rollback" : "",
          rolledBack: phase === "error",
        },
      });
    });
    const panel = page.getByRole("region", { name: "Updates", exact: true });
    try {
      // Start the control check when the panel mounts, after Core startup.
      await Promise.all([
        page.waitForRequest("**/api/v1/updates/preferences"),
        page.goto(url + "/#settings/updates"),
      ]);
      await expect(panel.getByLabel("Update mode")).toBeEnabled();
      page.on("load", () => loads++);
      if (scenario === "held feed") {
        await expect(panel).toContainText("Fixture rollback");
        expect(posts).toBe(0);
        return;
      }
      const late = scenario === "close" || scenario === "session change";
      await page.route("**/api/v1/health", async (route) => {
        probes++;
        if (late) await held;
        if (probes === 1 && scenario === "restart")
          return route.fulfill({ body: "{", contentType: "application/json" });
        const version =
          late || (scenario === "restart" && probes >= 4)
            ? latestVersion
            : probes === 3
              ? "8.7.6"
              : health.version;
        await route.fulfill({
          json: {
            ...health,
            version,
            instanceId:
              scenario === "restart" && probes === 4
                ? "otherInstance123456"
                : health.instanceId,
          },
        });
      });
      if (scenario === "timeout") await page.clock.install();
      await panel
        .getByRole("button", { name: "Update now", exact: true })
        .click();
      if (scenario === "completion") {
        await expect.poll(() => feeds).toBeGreaterThan(1);
        await expect(
          panel.getByRole("button", { name: "Update now", exact: true }),
        ).toBeEnabled();
        expect(feeds).toBe(2);
      } else if (scenario === "disconnect") {
        await expect(panel).toContainText("Fixture rollback");
        await expect(panel).toContainText("Rolled back");
      } else if (scenario === "lost POST" || scenario === "different request") {
        await expect(panel.getByRole("alert")).toContainText("Refresh");
        await expect(panel).not.toContainText("Fixture rollback");
        expect(probes).toBe(0);
      } else if (late) {
        await expect.poll(() => probes).toBe(1);
        if (scenario === "close") await page.keyboard.press("Escape");
        else {
          await page.route("**/api/v1/updates/preferences", (route) =>
            route.fulfill({ status: 401, json: { error: "session ended" } }),
          );
          await panel.getByLabel("Update mode").selectOption("manual");
        }
        await expect(panel).toHaveCount(0);
        release();
        await page.waitForTimeout(650);
      } else if (scenario === "timeout") {
        await expect.poll(() => probes).toBeGreaterThan(0);
        await page.clock.fastForward(330000);
        await expect(panel.getByRole("alert")).toContainText("Refresh");
        await expect(
          panel.getByRole("button", { name: "Refresh", exact: true }),
        ).toBeEnabled();
      } else {
        await expect.poll(() => loads, { timeout: 9000 }).toBe(1);
        expect(probes).toBeGreaterThanOrEqual(5);
      }
      expect(posts).toBe(1);
      expect(loads).toBe(scenario === "restart" ? 1 : 0);
    } finally {
      release();
    }
  });
}
