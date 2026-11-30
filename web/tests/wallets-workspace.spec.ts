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

  // Wallet appears in sidebar with zero "Devnet" / "Fased wallet" badge spam, balance auto-loads, and WEN Mining is ready.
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

  const overview = page.locator(".wt-wmain");
  await expect(overview).toContainText("WEN Mining");
  await expect(overview).toContainText("Ready to mine");
  await expect(overview).toContainText("Max per round (SOL)");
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

  // 4. Network & RPC tab shows Workspace RPC inheritance, fails gracefully on fake Helius key (no modal loop), supports Per-Wallet Override + reset.
  await page.getByRole("tab", { name: "Network & RPC", exact: true }).click();
  await expect(overview).toContainText("Current Connection");
  await expect(overview).toContainText("Workspace RPC");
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

  // 5. Limits & Safety tab hides raw program IDs behind collapsed Advanced controls.
  await page.getByRole("tab", { name: "Limits & Safety", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Ask every time", exact: true }),
  ).toBeVisible();
  await expect(page.getByLabel("Allowed programs")).not.toBeVisible();
  await page.getByText("Advanced controls", { exact: true }).click();
  await expect(page.getByLabel("Allowed programs")).toBeVisible();

  // 6. Create a Trading wallet inheriting Workspace RPC automatically and verify Trading & Agents attachment controls.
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
