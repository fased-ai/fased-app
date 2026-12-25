import { expect, test } from "@playwright/test";
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { once } from "node:events";
import { chmod, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { binary, captureScreenshot, exec } from "./helpers/core-fixture.ts";

async function startRemoteSigner(rootDir: string) {
  const signerDir = join(rootDir, "signer");
  await mkdir(signerDir, { recursive: true, mode: 0o700 });
  const sockPath = join(rootDir, "signer.sock");
  const token = randomBytes(32).toString("hex");
  const signerBootstrap = join(rootDir, "signer-bootstrap.token");
  const appBootstrap = join(rootDir, "app-bootstrap.token");
  await writeFile(signerBootstrap, token, { mode: 0o600 });
  await chmod(signerBootstrap, 0o600);
  await writeFile(appBootstrap, token, { mode: 0o600 });
  await chmod(appBootstrap, 0o600);

  // Release acceptance supplies a disposable, unlocked OS keyring.
  const protectedSigner = process.env.FASED_TEST_PROTECTED_SIGNER === "1";
  let signerOut = "";
  const signer = spawn(
    binary,
    [
      "signer-daemon",
      "--data-dir",
      signerDir,
      "--socket",
      sockPath,
      "--require-owner-auth",
      "--owner-bootstrap-token-file",
      signerBootstrap,
      protectedSigner ? "--require-os-kek" : "--allow-insecure-dev-kek",
    ],
    { env: process.env },
  );
  signer.stdout.on("data", (d) => (signerOut += String(d)));
  signer.stderr.on("data", (d) => (signerOut += String(d)));
  try {
    await expect
      .poll(() => signerOut.includes('"status":"listening"'))
      .toBe(true);
  } catch (error) {
    if (signer.exitCode === null) {
      const exited = once(signer, "exit");
      signer.kill("SIGTERM");
      await exited;
    }
    await rm(rootDir, { recursive: true, force: true });
    throw error;
  }

  return {
    sockPath,
    appBootstrap,
    async stop() {
      if (signer.exitCode === null) {
        const exited = once(signer, "exit");
        signer.kill("SIGTERM");
        await exited;
      }
    },
  };
}

test("Remote SSH pairing flow, device management, revocation, and logout stay clean", async ({
  page,
  browser,
  isMobile,
}) => {
  const remoteDir = await mkdtemp(join(tmpdir(), "fased-pair-"));
  const signer = await startRemoteSigner(remoteDir);
  let daemonOut = "";
  const daemon = spawn(
    binary,
    [
      "serve",
      "--instance-location",
      "remote",
      "--remote-transport",
      "ssh",
      "--custody-socket",
      signer.sockPath,
      "--custody-bootstrap-token-file",
      signer.appBootstrap,
      "--listen",
      "127.0.0.1:0",
      "--data-dir",
      remoteDir,
    ],
    { env: process.env },
  );
  daemon.stdout.on("data", (d) => (daemonOut += String(d)));
  daemon.stderr.on("data", (d) => (daemonOut += String(d)));

  try {
    await expect
      .poll(() => daemonOut.includes('"event":"listening"'))
      .toBe(true);
    const remoteURL = JSON.parse(
      daemonOut
        .trim()
        .split("\n")
        .find((line) => line.includes('"event":"listening"'))!,
    ).url as string;

    // 1. Unclaimed Remote SSH gate shows Pair this device cleanly without password fields.
    await page.goto(remoteURL);
    await expect(
      page.getByRole("heading", { name: "Pair this device", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByLabel("Pairing code", { exact: true }),
    ).toBeVisible();
    await expect(page.locator('input[type="password"]')).toHaveCount(0);
    await expect(page.getByText("Remote", { exact: true })).toBeVisible();

    // 2. CLI `pair --json` produces one-time #pair= URL -> mandatory Owner Password -> #overview (Dashboard).
    const { stdout: pairRaw } = await exec(binary, [
      "pair",
      "--data-dir",
      remoteDir,
      "--origin",
      remoteURL,
      "--label",
      "PlaywrightPrimary",
      "--json",
    ]);
    const issued = JSON.parse(pairRaw) as {
      id: string;
      code: string;
      url: string;
      sshCommand?: string;
    };
    expect(issued.code).toHaveLength(43);
    expect(issued.url).toContain("#pair=");
    expect(issued.sshCommand).toContain("ssh -N -L 127.0.0.1:");

    await page.goto(issued.url);
    expect(page.url()).not.toContain("#pair=");
    await expect(
      page.getByRole("heading", { name: "Create Owner Password", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Skip for now", exact: true }),
    ).toHaveCount(0);
    await page
      .getByLabel("New owner password", { exact: true })
      .fill("fased-remote-owner-pass-2026");
    await page
      .getByLabel("Confirm Owner Password", { exact: true })
      .fill("fased-remote-owner-pass-2026");
    await page
      .getByRole("button", { name: "Set password & continue", exact: true })
      .click();
    await expect(
      page.getByRole("button", { name: "Sign out", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("heading", { name: "Dashboard", exact: true }),
    ).toBeVisible();

    // 3. Settings -> Connection shows Devices panel and issues a link for a second device.
    await page.goto(remoteURL + "/#settings/connection");
    await expect(
      page.getByRole("heading", { name: "Devices", exact: true }),
    ).toBeVisible();
    await expect(page.getByText(/PlaywrightPrimary/)).toBeVisible();
    await expect(page.getByText("This device", { exact: true })).toBeVisible();

    await page.getByRole("button", { name: "Add device", exact: true }).click();
    const inviteInput = page.getByLabel("Open on your other device", {
      exact: true,
    });
    await expect(inviteInput).toBeVisible();
    await expect(
      page.getByText("Private one-time link", { exact: false }),
    ).toBeVisible();
    const secondURL = await inviteInput.inputValue();
    await page.getByRole("button", { name: "Hide link", exact: true }).click();
    await expect(inviteInput).toHaveCount(0);
    expect(secondURL).toContain("#pair=");

    // 4. Second browser context pairs cleanly and can then be revoked from device 1.
    const context2 = await browser.newContext();
    try {
      const page2 = await context2.newPage();
      await page2.goto(secondURL);
      await expect(
        page2.getByRole("button", { name: "Sign out", exact: true }),
      ).toBeVisible();

      await page.reload();
      await page.goto(remoteURL + "/#settings/connection");
      const removeButton = page.getByRole("button", {
        name: "Remove",
        exact: true,
      });
      await expect(removeButton).toHaveCount(1);
      await captureScreenshot(page, {
        path: `.evidence/remote-pair-devices-${isMobile ? "mobile" : "desktop"}.png`,
        fullPage: true,
      });
      await removeButton.click();
      await expect(removeButton).toHaveCount(0);

      // Revoked second context immediately loses access on reload (shows Sign in with Owner password).
      await page2.reload();
      await expect(
        page2.getByRole("heading", { name: "Sign in", exact: true }),
      ).toBeVisible();
      await expect(
        page2.getByRole("button", { name: "Use pairing code", exact: true }),
      ).toBeVisible();
    } finally {
      await context2.close();
    }

    // 5. Explicit Sign out persists across reload, switches to pairing form, and rejects already-used code.
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Sign out", exact: true }).click();
    await expect(
      page.getByRole("heading", { name: "Sign in", exact: true }),
    ).toBeVisible();
    await page.reload();
    await expect(
      page.getByRole("heading", { name: "Sign in", exact: true }),
    ).toBeVisible();
    await page
      .getByRole("button", { name: "Use pairing code", exact: true })
      .click();
    await expect(
      page.getByRole("heading", { name: "Pair this device", exact: true }),
    ).toBeVisible();

    await page.getByLabel("Pairing code", { exact: true }).fill(issued.code);
    await page.getByRole("button", { name: "Pair", exact: true }).click();
    await expect(page.getByRole("alert")).toContainText(
      /invalid|expired|used/i,
    );

    // 6. Fresh manual code entry pairs into the workspace.
    const { stdout: pair2Raw } = await exec(binary, [
      "pair",
      "--data-dir",
      remoteDir,
      "--origin",
      remoteURL,
      "--json",
    ]);
    const issued2 = JSON.parse(pair2Raw) as { code: string };
    await page.getByLabel("Pairing code", { exact: true }).fill(issued2.code);
    await page.getByRole("button", { name: "Pair", exact: true }).click();
    await expect(
      page.getByRole("button", { name: "Sign out", exact: true }),
    ).toBeVisible();
  } finally {
    if (daemon.exitCode === null) {
      const exited = once(daemon, "exit");
      daemon.kill("SIGTERM");
      await exited;
    }
    await signer.stop();
    await rm(remoteDir, { recursive: true, force: true });
  }
});

for (const choice of ["Skip", "Add Passkey"] as const) {
  test(`Tailscale pairing reaches Dashboard in the same tab via ${choice}`, async ({
    page,
  }) => {
    await checkRemoteOnboarding(page, choice);
  });
}

async function checkRemoteOnboarding(
  page: import("@playwright/test").Page,
  choice: "Skip" | "Add Passkey",
) {
  const remoteDir = await mkdtemp(join(tmpdir(), "fased-ts-"));
  const signer = await startRemoteSigner(remoteDir);
  let daemonOut = "";
  const daemon = spawn(
    binary,
    [
      "serve",
      "--instance-location",
      "remote",
      "--remote-transport",
      "ssh",
      "--custody-socket",
      signer.sockPath,
      "--custody-bootstrap-token-file",
      signer.appBootstrap,
      "--listen",
      "127.0.0.1:0",
      "--data-dir",
      remoteDir,
    ],
    { env: process.env },
  );
  daemon.stdout.on("data", (d) => (daemonOut += String(d)));
  daemon.stderr.on("data", (d) => (daemonOut += String(d)));

  try {
    await expect
      .poll(() => daemonOut.includes('"event":"listening"'))
      .toBe(true);
    const remoteURL = JSON.parse(
      daemonOut
        .trim()
        .split("\n")
        .find((line) => line.includes('"event":"listening"'))!,
    ).url as string;

    let remoteAuthCalls = 0;
    await page.route("**/api/v1/auth/remote", async (route) => {
      remoteAuthCalls++;
      await route.fulfill({
        status: 401,
        json: { error: "Use an approved device or a setup link." },
      });
    });
    await page.route("**/api/v1/auth/state", async (route) => {
      const res = await route.fetch();
      const body = (await res.json()) as Record<string, unknown>;
      await route.fulfill({
        response: res,
        json: {
          ...body,
          remoteAccess: true,
          remoteEnrolled: false,
          pairingAvailable: true,
          remoteTransport: "tailscale",
        },
      });
    });

    // Unclaimed Tailscale URL without #pair= renders pairing form instead of dead Connect button.
    await page.goto(remoteURL);
    await expect(
      page.getByRole("heading", { name: "Pair this device", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Connect", exact: true }),
    ).toHaveCount(0);

    // One-click #pair= URL pairs without racing /api/v1/auth/remote.
    const { stdout: pairRaw } = await exec(binary, [
      "pair",
      "--data-dir",
      remoteDir,
      "--origin",
      remoteURL,
      "--label",
      "TailscalePrimary",
      "--json",
    ]);
    const issued = JSON.parse(pairRaw) as { url: string };
    // Numeric loopback skips WebAuthn. localhost exercises the same optional
    // step as private HTTPS with a real signer and simulated Tailscale state.
    const link = new URL(issued.url);
    link.hostname = "localhost";
    await page.goto(link.href);
    const firstDocument = await page.evaluateHandle(() => window.document);
    await expect(
      page.getByRole("heading", { name: "Create Owner Password", exact: true }),
    ).toBeVisible();
    await page
      .getByLabel("New owner password", { exact: true })
      .fill("fased-tailscale-owner-pass-2026");
    await page
      .getByLabel("Confirm Owner Password", { exact: true })
      .fill("fased-tailscale-owner-pass-2026");
    await page
      .getByRole("button", { name: "Set password & continue", exact: true })
      .click();
    const offer = page.getByTestId("passkey-onboarding-step");
    await expect(offer).toBeVisible();
    if (choice === "Add Passkey") {
      const cdp = await page.context().newCDPSession(page);
      await cdp.send("WebAuthn.enable");
      await cdp.send("WebAuthn.addVirtualAuthenticator", {
        options: {
          protocol: "ctap2",
          transport: "internal",
          hasResidentKey: true,
          hasUserVerification: true,
          isUserVerified: true,
          automaticPresenceSimulation: true,
        },
      });
    }
    let registrations = 0;
    page.on("response", (response) => {
      if (
        response.ok() &&
        new URL(response.url()).pathname ===
          "/api/v1/auth/passkeys/register/finish"
      )
        registrations++;
    });
    await offer.getByRole("button", { name: choice, exact: true }).click();
    await expect(
      page.getByRole("heading", { name: "Dashboard", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Sign out", exact: true }),
    ).toBeVisible();
    expect(
      await firstDocument.evaluate((original) => original === window.document),
    ).toBe(true);
    expect(page.url()).not.toContain("#pair=");
    expect(registrations).toBe(choice === "Add Passkey" ? 1 : 0);
    expect(remoteAuthCalls).toBe(0);
    await expect(
      page.getByText("Use an approved device or a setup link."),
    ).toHaveCount(0);
  } finally {
    if (daemon.exitCode === null) {
      const exited = once(daemon, "exit");
      daemon.kill("SIGTERM");
      await exited;
    }
    await signer.stop();
    await rm(remoteDir, { recursive: true, force: true });
  }
}
