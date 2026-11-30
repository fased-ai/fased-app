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

  // 1. Configure Workspace Solana RPC once (shared across all wallets) via the top Global RPC bar.
  const globalRpcBar = page.getByRole("region", {
    name: "Workspace Solana RPC",
    exact: true,
  });
  await expect(globalRpcBar).toBeVisible();
  await globalRpcBar
    .getByRole("button", { name: "Configure", exact: true })
    .click();
  const globalRpcDialog = page.getByRole("dialog", {
    name: "Workspace Solana RPC",
    exact: true,
  });
  await expect(globalRpcDialog).toBeVisible();
  await globalRpcDialog
    .getByRole("button", { name: "Custom URL", exact: true })
    .click();
  await globalRpcDialog
    .getByLabel("RPC URL", { exact: true })
    .fill("https://api.devnet.solana.com");
  await globalRpcDialog
    .getByRole("button", { name: "Save for all wallets", exact: true })
    .click();

  // Owner Confirmation step-up modal appears cleanly ON TOP with zero overlapping background dialog.
  const confirmDialog = page.getByRole("dialog", {
    name: "Owner Confirmation",
    exact: true,
  });
  await expect(confirmDialog).toBeVisible();
  await expect(
    page.locator('dialog[open]:not([data-dialog-obscured="true"])'),
  ).toHaveCount(1);
  await expect(
    page.locator('dialog[open][data-dialog-obscured="true"]'),
  ).toHaveCount(1);

  // Wrong password displays an inline alert INSIDE the confirmation modal (never hidden behind backdrop).
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill("wrong-password-test");
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog.getByRole("alert")).toContainText(/incorrect/i);
  await expect(confirmDialog).toBeVisible();

  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog).toBeHidden();
  await expect(globalRpcDialog).toBeHidden();
  await expect(globalRpcBar).toContainText("api.devnet.solana.com");

  // 2. Create a Mining wallet inheriting Workspace Solana RPC cleanly (no per-wallet RPC re-entry!).
  await page.getByRole("button", { name: "New", exact: true }).click();
  const createDialog = page.getByRole("dialog", {
    name: "Add Wallet",
    exact: true,
  });
  await expect(createDialog).toBeVisible();
  // Unified modal standard: 14px radius and real inner body padding (never flush 0px edges).
  const modalMetrics = await createDialog.evaluate((el) => {
    const style = getComputedStyle(el);
    const body = el.querySelector(":scope > :not(.dialog-heading)");
    const bodyStyle = body ? getComputedStyle(body) : null;
    return {
      borderRadius: style.borderRadius,
      paddingLeft: bodyStyle ? parseFloat(bodyStyle.paddingLeft) : 0,
      paddingRight: bodyStyle ? parseFloat(bodyStyle.paddingRight) : 0,
    };
  });
  expect(modalMetrics.borderRadius).toBe("14px");
  expect(modalMetrics.paddingLeft).toBeGreaterThanOrEqual(14);
  expect(modalMetrics.paddingRight).toBeGreaterThanOrEqual(14);

  await createDialog
    .getByRole("button", { name: "WEN Mining", exact: true })
    .click();
  await createDialog.getByLabel("Wallet name").fill("Mining Alpha");
  await expect(createDialog).toContainText("Uses workspace RPC");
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

  // Wallet creates cleanly in 1 step (no 2-step Wallet Created double-password wall!) with inline Activate in Tokens tab.
  await expect(createDialog).toBeHidden();
  await expect(
    page.getByRole("heading", { name: "Mining Alpha", level: 2, exact: true }),
  ).toBeVisible();
  const heroHeaderText = await page.locator(".wt-whero-id").innerText();
  expect(heroHeaderText).not.toContain("Devnet");
  expect(heroHeaderText).not.toContain("Mainnet");
  expect(heroHeaderText).not.toContain("Fased wallet");
  const sidebarText = await page.locator(".wt-wlist").innerText();
  expect(sidebarText).not.toContain("Devnet");
  expect(sidebarText).not.toContain("Mainnet");
  expect(sidebarText).not.toContain("Fased wallet");
  await expect(page.locator(".wt-whero-bal")).toContainText(
    /\d+(?:\.\d+)? SOL/,
  );

  // Activate WEN Mining inline from Tokens tab.
  const overview = page.locator(".wt-wmain");
  await expect(overview).toContainText("WEN Mining");
  await overview.getByRole("button", { name: "Activate", exact: true }).click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog).toBeHidden();
  await expect(overview).toContainText("Ready to mine");
  await expect(overview).not.toContainText("Manual Trading");

  // 3. Receive modal shows local SVG QR code with full address.
  await page.getByRole("button", { name: "Receive", exact: true }).click();
  const receiveDialog = page.getByRole("dialog", {
    name: "Receive · Mining Alpha",
    exact: true,
  });
  await expect(receiveDialog.locator("svg rect").first()).toBeVisible();
  await receiveDialog
    .getByRole("button", { name: "Close dialog", exact: true })
    .click();

  // 3b. Unified Send modal uses single searchable held-asset dropdown (zero Send SOL / Send Token split!).
  await page.getByRole("button", { name: "Send", exact: true }).click();
  const sendDialog = page.getByRole("dialog", {
    name: "Send · Mining Alpha",
    exact: true,
  });
  await expect(sendDialog).toBeVisible();
  await expect(
    sendDialog.getByRole("button", { name: "Select asset", exact: true }),
  ).toBeVisible();
  await expect(
    sendDialog.getByRole("tab", { name: "Send SOL", exact: true }),
  ).toHaveCount(0);
  await expect(
    sendDialog.getByRole("button", { name: "Max", exact: true }),
  ).toBeVisible();
  await sendDialog
    .getByRole("button", { name: "Close dialog", exact: true })
    .click();

  // 4. Permissions & Safety tab consolidates Limits, Quotas, Auto-Sweep, RPC Override, and gated Local Private Key Export.
  await page
    .getByRole("tab", { name: "Permissions & Safety", exact: true })
    .click();
  await expect(
    page.getByRole("button", { name: "Ask every time", exact: true }),
  ).toBeVisible();
  await expect(overview).toContainText("Auto-Sweep to Vault");
  await expect(overview).toContainText("Current Connection");
  await expect(overview).toContainText("Workspace RPC");

  // Advanced controls & Risk Quotas disclosures work cleanly.
  await expect(page.getByLabel("Allowed programs")).not.toBeVisible();
  await page.getByText("Advanced controls", { exact: true }).click();
  await expect(page.getByLabel("Allowed programs")).toBeVisible();

  // Fake Helius key fails live RPC check cleanly after step-up (no infinite password modal loop) and keeps user input intact.
  await page
    .getByLabel(/Helius API Key/)
    .fill("https://devnet.helius-rpc.com/?api-key=test-devnet-key");
  await page.getByRole("button", { name: "Save RPC", exact: true }).click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog).toBeHidden();
  await expect(page.locator(".wt-notice-err").first()).toBeVisible();
  await expect(page.getByLabel(/Helius API Key/)).toHaveValue(
    "https://devnet.helius-rpc.com/?api-key=test-devnet-key",
  );

  // Saving a valid per-wallet Public Solana RPC override succeeds cleanly and shows Dedicated override + Use Workspace RPC reset.
  await page
    .getByRole("button", { name: "Public Solana", exact: true })
    .click();
  await page.getByRole("button", { name: "Save RPC", exact: true }).click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog).toBeHidden();
  await expect(page.locator(".wt-notice-ok").first()).toContainText(
    "RPC updated",
  );
  await expect(overview).toContainText("Dedicated override");

  // Reset wallet back to inheriting Workspace RPC cleanly.
  await page
    .getByRole("button", { name: "Use Workspace RPC", exact: true })
    .click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog).toBeHidden();
  await expect(overview).toContainText("Workspace RPC");

  // 5. Local-only gated Export Private Key modal via Hero overflow menu (requires risk ack + fresh step-up -> blurred Base58 + Solana CLI JSON + 30s auto-wipe).
  await page
    .getByRole("button", { name: "Wallet actions", exact: true })
    .click();
  await page
    .getByRole("menuitem", { name: "Export Private Key", exact: true })
    .click();
  const exportDialog = page.getByRole("dialog", {
    name: "Export Private Key · Mining Alpha",
    exact: true,
  });
  await expect(exportDialog).toBeVisible();
  const revealBtn = exportDialog.getByRole("button", {
    name: "Reveal Private Key",
    exact: true,
  });
  await expect(revealBtn).toBeDisabled();
  await exportDialog.getByRole("checkbox").check();
  await expect(revealBtn).toBeEnabled();
  await revealBtn.click();
  await expect(confirmDialog).toBeVisible();
  await confirmDialog
    .getByLabel("Owner password", { exact: true })
    .fill(fixturePassword);
  await confirmDialog
    .getByRole("button", { name: "Confirm", exact: true })
    .click();
  await expect(confirmDialog).toBeHidden();
  await expect(exportDialog).toContainText("Phantom / Backpack (Base58)");
  await expect(exportDialog).toContainText("Auto-clearing in");
  await exportDialog
    .getByRole("button", { name: "Clear & Close", exact: true })
    .click();

  // 6. Create a Trading wallet inheriting Workspace RPC automatically, verify All Wallets rollup & Trading & Agents controls.
  await page.getByRole("button", { name: "New", exact: true }).click();
  await createDialog
    .getByRole("button", { name: "Trading", exact: true })
    .click();
  await createDialog.getByLabel("Wallet name").fill("Main Trader");
  await expect(createDialog).toContainText("Uses workspace RPC");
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

  await expect(createDialog).toBeHidden();
  await expect(
    page.getByRole("heading", { name: "Main Trader", level: 2, exact: true }),
  ).toBeVisible();
  await expect(overview).toContainText("Trading & Agents");
  await expect(overview).toContainText("Manual Trading");
  await expect(overview).toContainText("Hyperliquid");

  // All Wallets portfolio rollup appears in sidebar with 2+ wallets.
  await page.getByRole("button", { name: /All Wallets/ }).click();
  await expect(
    page.getByRole("heading", { name: "All Wallets", level: 2, exact: true }),
  ).toBeVisible();
  await expect(overview).toContainText("Combined Holdings");
  await page.locator(".wt-wlist").getByText("Main Trader").click();
  await expect(
    page.getByRole("heading", { name: "Main Trader", level: 2, exact: true }),
  ).toBeVisible();

  // 7. Phase 2 Universal Token Engine: USD valuation, token search API, CSP-safe icon proxy, and live Activity tab.
  const tokenChecks = await page.evaluate(async () => {
    const raw = (sessionStorage.getItem("fased.core.session.v1") || "").trim();
    let token = raw;
    if (raw.startsWith("{")) {
      try {
        token = JSON.parse(raw).token || "";
      } catch {
        token = raw;
      }
    }
    const headers: Record<string, string> = {};
    if (token) headers.Authorization = `Bearer ${token}`;
    const searchRes = await fetch("/api/v1/solana/tokens/search?q=USDC", {
      headers,
    });
    const searchJson = await searchRes.json();
    const iconRes = await fetch(
      "/api/v1/solana/token-icon?mint=EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
      { headers },
    );
    const dataUriRes = await fetch(
      "/api/v1/solana/token-icon?mint=EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v&format=datauri",
      { headers },
    );
    const dataUriJson = await dataUriRes.json();
    return {
      searchStatus: searchRes.status,
      searchTokens: searchJson.tokens,
      iconStatus: iconRes.status,
      iconCt: iconRes.headers.get("content-type") || "",
      dataUriStatus: dataUriRes.status,
      dataUri: dataUriJson.dataUri || "",
    };
  });
  expect(tokenChecks.searchStatus).toBe(200);
  expect(
    tokenChecks.searchTokens.some(
      (tok: { symbol?: string; logoUri?: string }) =>
        tok.symbol === "USDC" &&
        typeof tok.logoUri === "string" &&
        tok.logoUri.startsWith("/api/v1/solana/token-icon?mint="),
    ),
  ).toBe(true);
  expect(tokenChecks.iconStatus).toBe(200);
  expect(tokenChecks.iconCt).toMatch(/^image\//);
  expect(tokenChecks.dataUriStatus).toBe(200);
  expect(tokenChecks.dataUri).toMatch(/^data:image\//);

  await page.getByRole("tab", { name: /^Activity/ }).click();
  await expect(page.getByRole("tab", { name: "Transfers" })).toBeVisible();
  await expect(
    page.getByRole("button", { name: "Refresh activity", exact: true }),
  ).toBeVisible();
});
