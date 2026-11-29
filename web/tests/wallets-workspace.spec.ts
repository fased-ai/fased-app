import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { openOwnerSetup } from "../../scripts/fixture-owner-setup.mjs";
import {
  dir,
  fixturePassword,
  installCoreFixture,
  revealControl,
  url,
} from "./helpers/core-fixture.ts";

installCoreFixture();

test("Wallets workspace creates Mining & Trading wallets with step-up, updates RPC cleanly, and has zero dev jargon", async ({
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

  await page.goto(url + "/#wallets/accounts");
  await expect(
    page.getByRole("heading", { name: "Wallets", level: 1, exact: true }),
  ).toBeVisible();

  // Top nav highlights icon-only Wallets button with zero desktop More dropdown.
  const walletsPill = page.locator(".shell-wallets-pill");
  if (await walletsPill.isVisible()) {
    await expect(walletsPill).toHaveAttribute("data-active", "true");
    await expect(walletsPill).toHaveText("");
    await expect(page.locator(".shell-more-toggle")).toHaveCount(0);
  }

  // Zero legacy Host Signer / developer jargon on a clean workspace.
  const bodyText = await page.locator("main").innerText();
  for (const forbidden of [
    "Host Signer",
    "Legacy Host Signer",
    "Agentic Auto",
    "Verify Genesis",
    "Pinned Genesis",
    "Apply Policy",
  ]) {
    expect(bodyText).not.toContain(forbidden);
  }

  // 1. Create a Mining wallet (Public Solana Devnet) -> prompts step-up -> instant Mining activation.
  await page.getByRole("button", { name: "New", exact: true }).click();
  const createDialog = page.getByRole("dialog", {
    name: "Add Wallet",
    exact: true,
  });
  await createDialog
    .getByRole("button", { name: "WEN Mining", exact: true })
    .click();
  await createDialog.getByLabel("Wallet name").fill("Devnet Miner");
  await createDialog
    .getByRole("button", { name: "Public Solana", exact: true })
    .click();
  await createDialog
    .getByRole("button", { name: "Create Wallet", exact: true })
    .click();

  // Owner Confirmation step-up modal appears cleanly (no 403 error).
  const confirmDialog = page.getByRole("dialog", {
    name: "Owner Confirmation",
    exact: true,
  });
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();

  // Wallet Created modal offers 1-click Mining activation right away.
  const createdDialog = page.getByRole("dialog", {
    name: "Wallet Created",
    exact: true,
  });
  await expect(createdDialog).toBeVisible();
  await createdDialog
    .getByRole("button", { name: "Activate for Mining", exact: true })
    .click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();

  // Wallet appears in sidebar, balance auto-loads, and WEN Mining is ready.
  await expect(
    page.getByRole("heading", { name: "Devnet Miner", level: 2, exact: true }),
  ).toBeVisible();
  await expect(page.locator(".wt-whero-bal")).toContainText(
    /\d+(?:\.\d+)? SOL/,
  );

  const overview = page.locator(".wt-wmain");
  await expect(overview).toContainText("WEN Mining");
  await expect(overview).toContainText("Ready to mine");
  await expect(overview).toContainText("Max per round (SOL)");
  await expect(overview).not.toContainText("Manual Trading");

  // 2. Receive modal shows local SVG QR code with full address.
  await page.getByRole("button", { name: "Receive", exact: true }).click();
  const receiveDialog = page.getByRole("dialog", {
    name: "Receive · Devnet Miner",
    exact: true,
  });
  await expect(receiveDialog.locator("svg rect").first()).toBeVisible();
  await receiveDialog
    .getByRole("button", { name: "Close dialog", exact: true })
    .click();

  // 3. Network & RPC tab locks wallet network and blocks cross-cluster Helius mismatch.
  await page.getByRole("tab", { name: "Network & RPC", exact: true }).click();
  await expect(overview).toContainText("Solana Devnet");
  await expect(overview).toContainText("Current Connection");
  await page
    .getByLabel(/Helius API Key/)
    .fill("https://mainnet.helius-rpc.com/?api-key=test-wrong-cluster");
  await page.getByRole("button", { name: "Save RPC", exact: true }).click();
  await expect(page.locator(".wt-notice-err").first()).toContainText(
    "Solana Devnet",
  );

  // 4. Limits & Safety tab hides raw program IDs behind collapsed Advanced controls.
  await page.getByRole("tab", { name: "Limits & Safety", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Ask every time", exact: true }),
  ).toBeVisible();
  await expect(page.getByLabel("Allowed programs")).not.toBeVisible();
  await page.getByText("Advanced controls", { exact: true }).click();
  await expect(page.getByLabel("Allowed programs")).toBeVisible();

  // 5. Create a Trading wallet and verify Trading & Agents attachment controls.
  await page.getByRole("button", { name: "New", exact: true }).click();
  await createDialog
    .getByRole("button", { name: "Trading", exact: true })
    .click();
  await createDialog.getByLabel("Wallet name").fill("Main Trader");
  await createDialog
    .getByRole("button", { name: "Public Solana", exact: true })
    .click();
  await createDialog
    .getByRole("button", { name: "Create Wallet", exact: true })
    .click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();

  await expect(createdDialog).toBeVisible();
  await createdDialog
    .getByRole("button", { name: "Later", exact: true })
    .click();

  await expect(
    page.getByRole("heading", { name: "Main Trader", level: 2, exact: true }),
  ).toBeVisible();
  await expect(overview).toContainText("Trading & Agents");
  await expect(overview).toContainText("Manual Trading");
  await expect(overview).toContainText("Hyperliquid");
});
