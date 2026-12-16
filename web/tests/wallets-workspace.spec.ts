import { expect, test } from "@playwright/test";
import { mkdir, readFile, rm } from "node:fs/promises";
import { createServer, type AddressInfo } from "node:http";
import { join } from "node:path";
import { openOwnerSetup } from "../../scripts/fixture-owner-setup.mjs";
import {
  dir,
  fixturePassword,
  installCoreFixture,
  revealControl,
  start,
  stop,
  url,
} from "./helpers/core-fixture.ts";

installCoreFixture();

const B58_ALPHABET =
  "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";

function decodeBase58To32(addr: string): Buffer {
  const bytes = [0];
  for (const ch of addr) {
    const val = B58_ALPHABET.indexOf(ch);
    if (val < 0) throw new Error(`Invalid base58 char: ${ch}`);
    let carry = val;
    for (let i = 0; i < bytes.length; i++) {
      carry += bytes[i] * 58;
      bytes[i] = carry & 0xff;
      carry >>= 8;
    }
    while (carry > 0) {
      bytes.push(carry & 0xff);
      carry >>= 8;
    }
  }
  for (const ch of addr) {
    if (ch === "1") bytes.push(0);
    else break;
  }
  const out = Buffer.alloc(32);
  const raw = Buffer.from(bytes.reverse());
  raw.copy(out, Math.max(0, 32 - raw.length));
  return out;
}

function buildMintBase64(decimals: number): string {
  const buf = Buffer.alloc(82);
  buf.writeUInt32LE(0, 0); // mintAuthority = None
  buf.writeUInt8(decimals, 44);
  buf.writeUInt8(1, 45); // isInitialized = true
  buf.writeUInt32LE(0, 46); // freezeAuthority = None
  return buf.toString("base64");
}

function buildTokenAccountBase64(mint: string, owner: string): string {
  const buf = Buffer.alloc(165);
  decodeBase58To32(mint).copy(buf, 0);
  decodeBase58To32(owner).copy(buf, 32);
  buf.writeUInt8(1, 108); // state = Initialized
  return buf.toString("base64");
}

const OSINT_USDC_MINT = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v";
const OSINT_WHALE_ADDR = "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp";
const OSINT_BINANCE_ADDR = "5tzFkiKscXHK5ZXCGbXZxdw7gTjjD1mBwuoFbhUvuAi9";
const OSINT_RAYDIUM_ADDR = "675kPX9MHTjS2zt1qfr1NYHuzeLXfQM9H24wFSUt1Mp8";
const OSINT_TRADER_ADDR = "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin";
const OSINT_BURN_ADDR = "1nc1nerator11111111111111111111111111111111";

const OSINT_TOKEN_ACCOUNTS: {
  address: string;
  owner: string;
  uiAmount: number;
}[] = [
  {
    address: "TokenAcctRayLP111111111111111111111111111111",
    owner: OSINT_RAYDIUM_ADDR,
    uiAmount: 184_000_000,
  },
  {
    address: "TokenAcctWhale111111111111111111111111111111",
    owner: OSINT_WHALE_ADDR,
    uiAmount: 68_000_000,
  },
  {
    address: "TokenAcctTrader11111111111111111111111111111",
    owner: OSINT_TRADER_ADDR,
    uiAmount: 54_000_000,
  },
  {
    address: "TokenAcctBurn1111111111111111111111111111111",
    owner: OSINT_BURN_ADDR,
    uiAmount: 41_000_000,
  },
];

async function startSolanaRpcStub(): Promise<{
  baseUrl: string;
  hostPort: string;
  close: () => Promise<void>;
}> {
  const srv = createServer((req, res) => {
    if (req.url?.startsWith("/fail")) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: "invalid api key" }));
      return;
    }
    let body = "";
    req.setEncoding("utf8");
    req.on("data", (chunk) => {
      body += chunk;
    });
    req.on("end", () => {
      let rpc: { id?: unknown; method?: string; params?: unknown[] } = {};
      try {
        rpc = JSON.parse(body || "{}");
      } catch {
        rpc = {};
      }
      let result: unknown = null;
      switch (rpc.method) {
        case "getGenesisHash":
          result = "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG";
          break;
        case "getSlot":
          result = 380000000;
          break;
        case "getBalance":
          result = {
            context: { slot: 380000000 },
            value: rpc.params?.[0] === OSINT_WHALE_ADDR ? 2_500_000_000 : 0,
          };
          break;
        case "getAccountInfo":
          result =
            rpc.params?.[0] === OSINT_USDC_MINT
              ? {
                  context: { slot: 380000000 },
                  value: {
                    lamports: 1_461_600,
                    owner: "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
                    data: [buildMintBase64(6), "base64"],
                    executable: false,
                    rentEpoch: 0,
                  },
                }
              : { context: { slot: 380000000 }, value: null };
          break;
        case "getTokenSupply":
          result = {
            context: { slot: 380000000 },
            value: {
              amount: "1000000000000000",
              decimals: 6,
              uiAmount: 1_000_000_000,
              uiAmountString: "1000000000",
            },
          };
          break;
        case "getTokenLargestAccounts":
          result = {
            context: { slot: 380000000 },
            value: OSINT_TOKEN_ACCOUNTS.map((ta) => ({
              address: ta.address,
              amount: String(ta.uiAmount * 1_000_000),
              decimals: 6,
              uiAmount: ta.uiAmount,
              uiAmountString: String(ta.uiAmount),
            })),
          };
          break;
        case "getMultipleAccounts": {
          const pubkeys = Array.isArray(rpc.params?.[0])
            ? (rpc.params[0] as string[])
            : [];
          const tokenOwnerByTA = new Map(
            OSINT_TOKEN_ACCOUNTS.map((ta) => [ta.address, ta.owner]),
          );
          result = {
            context: { slot: 380000000 },
            value: pubkeys.map((pk) => {
              const owner = tokenOwnerByTA.get(pk);
              if (owner) {
                return {
                  lamports: 2_039_280,
                  owner: "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
                  data: [
                    buildTokenAccountBase64(OSINT_USDC_MINT, owner),
                    "base64",
                  ],
                  executable: false,
                  rentEpoch: 0,
                };
              }
              return {
                lamports: 2_500_000_000,
                owner: "11111111111111111111111111111111",
                data: ["", "base64"],
                executable: false,
                rentEpoch: 0,
              };
            }),
          };
          break;
        }
        case "getTokenAccountsByOwner":
          result = { context: { slot: 380000000 }, value: [] };
          break;
        case "getLatestBlockhash":
          result = {
            context: { slot: 380000000 },
            value: {
              blockhash: "11111111111111111111111111111111",
              lastValidBlockHeight: 380000100,
            },
          };
          break;
        case "getRecentPrioritizationFees":
          result = [];
          break;
        case "getSignaturesForAddress":
          result =
            rpc.params?.[0] === OSINT_WHALE_ADDR
              ? [
                  {
                    signature: "5FundSig1111111111111111111111111111111111111",
                    blockTime: 1733500000,
                    err: null,
                  },
                  {
                    signature: "5OutSig1111111111111111111111111111111111111",
                    blockTime: 1733503600,
                    err: null,
                  },
                ]
              : [];
          break;
        case "getTransaction": {
          const sig = String(rpc.params?.[0] || "");
          if (sig.startsWith("5FundSig")) {
            result = {
              blockTime: 1733500000,
              meta: {
                fee: 5000,
                preBalances: [100_000_000_000, 0],
                postBalances: [14_999_995_000, 85_000_000_000],
                err: null,
              },
              transaction: {
                message: {
                  accountKeys: [
                    { pubkey: OSINT_BINANCE_ADDR, signer: true },
                    { pubkey: OSINT_WHALE_ADDR, signer: false },
                  ],
                },
              },
            };
          } else if (sig.startsWith("5OutSig")) {
            result = {
              blockTime: 1733503600,
              meta: {
                fee: 5000,
                preBalances: [85_000_000_000, 0],
                postBalances: [73_749_995_000, 11_250_000_000],
                err: null,
              },
              transaction: {
                message: {
                  accountKeys: [
                    { pubkey: OSINT_WHALE_ADDR, signer: true },
                    { pubkey: OSINT_TRADER_ADDR, signer: false },
                  ],
                },
              },
            };
          } else {
            result = null;
          }
          break;
        }
      }
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ jsonrpc: "2.0", id: rpc.id ?? 1, result }));
    });
  });
  await new Promise<void>((resolve, reject) => {
    srv.once("error", reject);
    srv.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = srv.address() as AddressInfo;
  const hostPort = `127.0.0.1:${addr.port}`;
  return {
    baseUrl: `http://${hostPort}`,
    hostPort,
    close: () => new Promise<void>((resolve) => srv.close(() => resolve())),
  };
}

test("Wallets workspace creates Mining & Trading wallets with step-up, updates RPC cleanly, and has zero dev jargon", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const rpcStub = await startSolanaRpcStub();
  try {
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

    // Top nav highlights the Wallets workspace tab, shows the Portfolio summary pill, and exposes decoupled hubs under More.
    const walletsPill = page.locator(".shell-wallets-pill");
    await expect(walletsPill).toBeVisible();
    await expect(walletsPill).toContainText("$");
    const navWalletsLink = page.locator(
      '.shell-top-nav > a[href="#wallets/overview"]',
    );
    const moreToggle = page.locator(".shell-more-toggle");
    if (await moreToggle.isVisible()) {
      await expect(navWalletsLink).toHaveAttribute("aria-current", "page");
      await moreToggle.click();
      const moreMenu = page.locator("#shell-more-menu");
      await expect(moreMenu).toBeVisible();
      await expect(
        moreMenu.getByRole("link", { name: "Data & APIs", exact: true }),
      ).toBeVisible();
      await expect(
        moreMenu.getByRole("link", { name: /Notifications/ }),
      ).toBeVisible();
      await expect(
        moreMenu.getByRole("link", { name: "Agents", exact: true }),
      ).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(moreMenu).toHaveCount(0);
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

    // 1. Configure Default RPC once (shared across all wallets) via the top bar.
    const walletsSubbar = page.locator(".wt-wallets-subbar");
    await expect(walletsSubbar).toBeVisible();
    await expect(
      walletsSubbar.getByRole("tab", { name: /^Solana \d+$/ }),
    ).toBeVisible();
    await expect(
      walletsSubbar.getByRole("tab", { name: /^EVM \d+$/ }),
    ).toBeVisible();
    await expect(
      walletsSubbar.getByRole("tab", { name: /^API Wallets \d+$/ }),
    ).toBeVisible();
    await expect(
      walletsSubbar.getByRole("tab", { name: /^Watch \d+$/ }),
    ).toBeVisible();
    await expect(walletsSubbar).not.toContainText("Helius");

    await walletsSubbar
      .getByRole("button", { name: "Default RPC", exact: true })
      .click();
    const globalRpcDialog = page.getByRole("dialog", {
      name: "Default RPC",
      exact: true,
    });
    await expect(globalRpcDialog).toBeVisible();
    for (const clutter of [
      "Mainnet",
      "Devnet",
      "Custom URL",
      "Helius Devnet",
      "Helius Mainnet",
      "Public Devnet",
      "Public Mainnet",
    ]) {
      await expect(
        globalRpcDialog.getByRole("button", { name: clutter, exact: true }),
      ).toHaveCount(0);
    }
    await expect(
      globalRpcDialog.getByText("Backup RPC URL", { exact: true }),
    ).toHaveCount(0);
    await globalRpcDialog
      .getByLabel("RPC URL", { exact: true })
      .fill(rpcStub.baseUrl);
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

    // 2. Create a Mining wallet inheriting Default RPC cleanly (no per-wallet RPC re-entry!).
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
    await expect(createDialog).toContainText("Default RPC");
    await expect(createDialog).toContainText(rpcStub.hostPort);
    await createDialog
      .getByRole("button", { name: "Create Wallet", exact: true })
      .click();

    // 1-click ready creation: mining wallet is immediately ready with zero extra Activate/password popup.
    await expect(createDialog).toBeHidden();
    await expect(confirmDialog).toHaveCount(0);
    await expect(
      page.getByTestId("wallets-mainnet-live-enable-btn"),
    ).toHaveCount(0);
    await expect(
      page.getByRole("heading", {
        name: "Mining Alpha",
        level: 2,
        exact: true,
      }),
    ).toBeVisible();
    await expect(page.locator(".wt-whero-id")).toContainText("Active");
    await expect(page.locator(".wt-whero-id")).not.toContainText(
      "Setup needed",
    );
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
    await expect(
      overview.getByRole("button", { name: "Open Mine", exact: true }),
    ).toHaveCount(0);
    await expect(
      overview.getByRole("button", { name: "Open Trade", exact: true }),
    ).toHaveCount(0);
    await overview
      .getByRole("button", { name: "Rename wallet", exact: true })
      .click();
    await overview
      .getByLabel("Wallet name", { exact: true })
      .fill("Mining Beta");
    await overview
      .getByRole("button", { name: "Save name", exact: true })
      .click();
    await expect(page.locator(".wt-wlist")).toContainText("Mining Beta");
    await overview
      .getByRole("button", { name: "Rename wallet", exact: true })
      .click();
    await overview
      .getByLabel("Wallet name", { exact: true })
      .fill("Mining Alpha");
    await overview
      .getByRole("button", { name: "Save name", exact: true })
      .click();
    await expect(page.locator(".wt-wlist")).toContainText("Mining Alpha");
    await expect(
      overview.getByRole("tab", { name: "Swap", exact: true }),
    ).toHaveCount(0);
    await expect(
      overview.getByRole("button", { name: "Bridge", exact: true }),
    ).toHaveCount(0);
    await expect(
      overview.getByRole("tab", { name: "Portfolio", exact: true }),
    ).toBeVisible();
    await overview.getByRole("tab", { name: "Portfolio", exact: true }).click();
    await expect(overview).toContainText("Mining Performance");
    await overview.getByRole("tab", { name: "Assets", exact: true }).click();
    await expect(overview).not.toContainText("Manual Trading");
    await expect(overview.locator(".wt-woverview-kpis")).toBeVisible();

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

    // 4. Desktop 3-column Right Rail (Wallet Controls) or mobile Limits & Safety tab shows Automatic (Policy-Capped) for mining, Auto-Sweep, and Advanced RPC override.
    const inspectorAside = page.locator('aside[aria-label="Wallet Controls"]');
    const isWideDesktop = await inspectorAside.isVisible();
    const controls = isWideDesktop ? inspectorAside : overview;
    const ensureControlsVisible = async () => {
      if (!isWideDesktop) {
        await page
          .getByRole("tab", { name: "Limits & Safety", exact: true })
          .click();
      }
    };
    await ensureControlsVisible();
    await expect(controls).toBeVisible();
    await expect(
      controls.getByLabel("Automatic (Policy-Capped)", { exact: true }),
    ).toBeVisible();
    await expect(
      controls.getByRole("button", { name: "Manual", exact: true }),
    ).toHaveCount(0);
    // Strict Isolation (Option A): Mining wallet hides Swap tab and Bridge button cleanly.
    await expect(
      page.getByRole("tab", { name: "Swap", exact: true }),
    ).toHaveCount(0);
    await expect(
      page.getByRole("button", { name: "Bridge", exact: true }),
    ).toHaveCount(0);

    await expect(controls).toContainText("Auto-sweep excess to Vault");
    await expect(controls).toContainText("RPC Endpoint");
    await expect(controls).toContainText("Default");
    await expect(controls).not.toContainText("Workspace RPC");
    await expect(controls).not.toContainText("Provider");

    // Role-adapted Mining limits: no raw Allowed programs / Allowed actions clutter.
    await expect(controls.getByLabel("Allowed programs")).toHaveCount(0);
    await expect(controls.getByText("Auto-stake mined rewards")).toBeVisible();
    await expect(
      controls.getByText("Auto-sweep excess to Vault"),
    ).toBeVisible();

    await controls.getByText("RPC Endpoint", { exact: true }).click();
    await expect(controls).toContainText(rpcStub.hostPort);
    await controls.getByText("Override RPC", { exact: true }).click();

    // Failing RPC endpoint fails live RPC check cleanly after step-up (no infinite password modal loop) and keeps user input intact.
    const failingRpcUrl = `${rpcStub.baseUrl}/fail`;
    await controls
      .getByLabel("Primary RPC URL (leave blank to keep current)", {
        exact: true,
      })
      .fill(failingRpcUrl);
    await controls
      .getByRole("button", { name: "Save RPC", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(page.locator(".f-ntf-toast.is-error").first()).toBeVisible();
    await expect(page.locator(".wt-wallets-body > .wt-notice-err")).toHaveCount(
      0,
    );
    await expect(
      controls.getByLabel("Primary RPC URL (leave blank to keep current)", {
        exact: true,
      }),
    ).toHaveValue(failingRpcUrl);

    // Saving a valid per-wallet RPC override succeeds cleanly and shows Custom + Use default RPC reset.
    await controls
      .getByLabel("Primary RPC URL (leave blank to keep current)", {
        exact: true,
      })
      .fill(`${rpcStub.baseUrl}/override`);
    await controls
      .getByRole("button", { name: "Save RPC", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(
      page.locator(".f-ntf-toast").filter({ hasText: "RPC updated" }).first(),
    ).toBeVisible();
    await expect(page.locator(".wt-wallets-body > .wt-notice-ok")).toHaveCount(
      0,
    );
    await expect(controls).toContainText("Custom");

    // Reset wallet back to default RPC cleanly.
    await controls
      .getByRole("button", { name: "Use default RPC", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(controls).toContainText("Default");

    // 5. Local-only gated Export Private Key modal via Hero icon button (requires risk ack + fresh step-up -> blurred Base58 + Solana CLI JSON + 30s auto-wipe).
    await page
      .locator(".wt-whero-actions")
      .getByRole("button", { name: "Export Private Key", exact: true })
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

    // 6. Create a Trading wallet inheriting Default RPC automatically — born ready in 1 click (zero password popup, zero policy clutter).
    await page.getByRole("button", { name: "New", exact: true }).click();
    await createDialog
      .getByRole("button", { name: "Trading", exact: true })
      .click();
    await createDialog.getByLabel("Wallet name").fill("Main Trader");
    await expect(createDialog.getByLabel("Max per trade (SOL)")).toHaveValue(
      "5",
    );
    await expect(createDialog.getByLabel("Daily limit (SOL)")).toHaveValue(
      "25",
    );
    await expect(createDialog).toContainText("Default RPC");
    await createDialog
      .getByRole("button", { name: "Create Wallet", exact: true })
      .click();

    await expect(createDialog).toBeHidden();
    await expect(confirmDialog).toHaveCount(0);
    await expect(
      page.getByRole("heading", { name: "Main Trader", level: 2, exact: true }),
    ).toBeVisible();
    await expect(page.locator(".wt-whero-id")).toContainText("Active");
    await expect(page.locator(".wt-whero-id")).not.toContainText(
      "Setup needed",
    );
    await expect(overview).not.toContainText("Trading & Agents");
    await expect(overview).not.toContainText("Manual Trading");
    await expect(overview).not.toContainText("Allowed Trading Venues");
    await expect(overview).not.toContainText("Hyperliquid");
    await ensureControlsVisible();
    await expect(controls).toContainText("Quick-Trade Caps");
    await expect(controls).toContainText("Allow Tasks & Bots");
    await expect(controls).not.toContainText("Permissions & Guardrails");
    await expect(controls).not.toContainText("Min SOL reserve floor");
    await expect(controls).not.toContainText("Swaps & Orders");
    await expect(controls).not.toContainText("Block freezable tokens");
    await expect(
      controls.getByLabel("Automatic (Policy-Capped)", { exact: true }),
    ).toBeVisible();
    await expect(
      controls.getByRole("button", { name: "Manual", exact: true }),
    ).toHaveCount(0);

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
    await expect(
      overview.getByRole("tab", { name: "Swap", exact: true }),
    ).toBeVisible();
    await overview.getByRole("tab", { name: "Swap", exact: true }).click();
    await expect(overview).toContainText("Swap SOL → USDC");
    await expect(overview).not.toContainText("Price impact");
    await overview.getByRole("tab", { name: "Assets", exact: true }).click();

    // 7. Phase 2 Universal Token Engine: USD valuation, token search API, CSP-safe icon proxy, and live Activity tab.
    const tokenChecks = await page.evaluate(async () => {
      const raw = (
        sessionStorage.getItem("fased.core.session.v1") || ""
      ).trim();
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

    // Switch back to Mining Alpha: check Activity table glyphs & Drain -> Archive -> Restore lifecycle.
    await page.locator(".wt-wlist").getByText("Mining Alpha").click();
    await expect(
      page.getByRole("heading", {
        name: "Mining Alpha",
        level: 2,
        exact: true,
      }),
    ).toBeVisible();
    await expect(
      overview.locator(".wt-act-table .wrx-act-ico").first(),
    ).toBeVisible();

    await ensureControlsVisible();
    await controls.getByText("Manage Wallet", { exact: true }).click();
    await controls.getByRole("button", { name: "Drain", exact: true }).click();
    await expect(page.locator(".wt-whero-id")).toContainText("Draining");
    await expect(page.getByTestId("wallet-resume-drain-btn")).toBeVisible();
    await controls.getByRole("button", { name: "Remove", exact: true }).click();
    await controls
      .getByRole("button", { name: "Archive wallet", exact: true })
      .click();

    const archivedGroup = page.locator(".wt-warchived-group");
    await expect(archivedGroup).toContainText("Archived (1)");
    await archivedGroup.locator("summary").click();
    await archivedGroup.getByText("Mining Alpha").click();
    await ensureControlsVisible();
    await controls
      .getByRole("button", { name: "Restore", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(page.locator(".wt-wlist")).toContainText("Mining Alpha");

    // 8. Verify EVM tab native wallet creation & API Wallets Hyperliquid-only view.
    for (let i = 0; i < 3; i++) {
      const dismissBtn = page
        .locator(".f-ntf-banner-host")
        .getByRole("button", { name: "Dismiss notification" })
        .first();
      if (!(await dismissBtn.isVisible().catch(() => false))) break;
      await dismissBtn.click();
    }
    await walletsSubbar.getByRole("tab", { name: /^EVM / }).click();
    await page
      .getByRole("button", { name: "Create EVM Wallet", exact: true })
      .click();
    const evmCreateDialog = page.getByRole("dialog", {
      name: "Add EVM Wallet",
      exact: true,
    });
    await expect(evmCreateDialog).toBeVisible();
    await evmCreateDialog.getByLabel("Wallet name").fill("EVM Trader");
    await evmCreateDialog
      .getByRole("button", { name: "Create EVM Wallet", exact: true })
      .click();
    await expect(evmCreateDialog).toBeHidden();
    await expect(page.locator(".wt-wlist")).toContainText("EVM Trader");
    await expect(page.locator(".wt-whero-addr-row")).toContainText(/@wallet:/);

    // EVM NEAR Intents 1Click: Receive (Direct | Private Deposit), Send (Private Send toggle), and Bridge (Solana/Zcash/Bitcoin/EVM).
    await page.getByRole("button", { name: "Receive", exact: true }).click();
    const evmReceiveDlg = page.getByRole("dialog", { name: /^Receive · / });
    await expect(evmReceiveDlg).toBeVisible();
    await expect(
      evmReceiveDlg.getByRole("tab", {
        name: "Direct Address",
        selected: true,
      }),
    ).toBeVisible();
    await evmReceiveDlg.getByRole("tab", { name: /Private Deposit/ }).click();
    await expect(evmReceiveDlg.getByLabel("Target Network")).toContainText(
      "Arbitrum",
    );
    await expect(evmReceiveDlg.getByLabel("Fund From")).toContainText(
      "Zcash (ZEC · Zodl / Zashi)",
    );
    await evmReceiveDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    await page.getByRole("button", { name: "Send", exact: true }).click();
    const evmSendDlg = page.getByRole("dialog", { name: /^Send · / });
    await expect(evmSendDlg).toBeVisible();
    await evmSendDlg.getByLabel(/Private Send/i).check();
    await expect(evmSendDlg.locator(".wt-pal-label")).toContainText(
      "Private Send",
    );
    await expect(evmSendDlg.locator(".wt-pal-label")).not.toContainText("NEAR");
    await expect(evmSendDlg).toContainText("NEAR Intents");
    await expect(
      evmSendDlg.getByRole("button", {
        name: "Get Private Quote",
        exact: true,
      }),
    ).toBeVisible();
    await evmSendDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    await page.getByRole("button", { name: "Bridge", exact: true }).click();
    const evmBridgeDlg = page.getByRole("dialog", { name: /^Bridge · / });
    await expect(evmBridgeDlg).toBeVisible();
    await expect(evmBridgeDlg.getByLabel("Destination Chain")).toContainText(
      "Solana (SOL)",
    );
    await expect(evmBridgeDlg.getByLabel("Destination Chain")).toContainText(
      "Zcash (ZEC · Zodl)",
    );
    await expect(evmBridgeDlg.getByLabel("Destination Chain")).toContainText(
      "Bitcoin (BTC)",
    );
    await evmBridgeDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    await walletsSubbar.getByRole("tab", { name: /^API Wallets / }).click();
    await expect(page.locator(".wt-venue-panel")).toContainText("API Wallets");
    await expect(page.locator(".wt-venue-panel")).not.toContainText(
      "Trade-only · No withdrawals",
    );
    await expect(page.locator(".wt-venue-panel")).not.toContainText(
      "Routing & Execution APIs",
    );
    await expect(page.locator(".wt-venue-panel")).not.toContainText(
      "Exchange API",
    );
    await page
      .locator(".wt-venue-panel")
      .getByRole("button", { name: "API wallet setup guide", exact: true })
      .click();
    await expect(page.locator(".wt-help-popover")).toContainText(
      "Trade-only Exchange API Keys",
    );

    // Dedicated 5th tab RPC & Usage focuses strictly on Solana RPC, EVM RPC, & Per-Engine Solana RPC Quotas in a centered 2-col card grid (zero DEX/Chart API duplication).
    await walletsSubbar.getByRole("tab", { name: "RPC & Usage" }).click();
    await expect(page.getByTestId("usage-solana-rpc-card")).toBeVisible();
    await expect(page.getByTestId("usage-evm-rpc-card")).toBeVisible();
    await expect(page.getByTestId("usage-engine-quotas-card")).toBeVisible();
    await expect(page.getByLabel("RPC & Usage")).toContainText("Solana RPC");
    await expect(page.getByLabel("RPC & Usage")).toContainText("EVM RPC");
    await expect(page.getByLabel("RPC & Usage")).toContainText(
      "Per-Engine Solana RPC Quotas",
    );
    await expect(page.getByLabel("RPC & Usage")).toContainText("Investigate");
    await expect(page.getByLabel("RPC & Usage")).not.toContainText(
      "Chart Data Providers",
    );
    await expect(page.getByLabel("RPC & Usage")).not.toContainText("Birdeye");
    await expect(page.getByLabel("RPC & Usage")).not.toContainText(
      "CoinGecko Pro",
    );
    await expect(page.getByLabel("RPC & Usage")).not.toContainText("Mobula");
    await expect(page.getByLabel("RPC & Usage")).not.toContainText(
      "RocketX API key",
    );
    await expect(page.getByLabel("RPC & Usage")).not.toContainText(
      "Jupiter Swap API",
    );
    await expect(page.getByTestId("usage-open-data-hub-btn")).toBeVisible();

    // Bottom Signer status indicator reflects live ready Custody V2 signer (never Read-only).
    const signerDot = page.locator('[data-status-id="signer"]');
    await expect(signerDot).toHaveAttribute("data-status-tone", "ok");
    await expect(signerDot).toHaveAttribute("aria-label", /Ready/);

    // Full-screen #data hub renders all 5 clean 1-word sector tabs (AI | Exchanges | Onchain | News | History) with inline provider quotas, live telemetry, and zero legacy Trading API toggles.
    await page.goto(`${url}/#data/exchanges`);
    const dataHub = page.getByTestId("data-apis-hub");
    await expect(dataHub).toBeVisible();
    const expectedLabels: Record<string, string> = {
      ai: "AI",
      exchanges: "Exchanges",
      solana: "Onchain",
      macro: "News",
      storage: "History",
    };
    for (const [subTabId, label] of Object.entries(expectedLabels)) {
      const tabBtn = dataHub.getByTestId(`data-hub-tab-${subTabId}`);
      await expect(tabBtn).toBeVisible();
      await expect(tabBtn).toContainText(label);
    }
    await expect(dataHub.getByTestId("data-hub-tab-quotas")).toHaveCount(0);
    await expect(dataHub.getByRole("tab", { name: /Chain RPCs/ })).toHaveCount(
      0,
    );
    await expect(dataHub.getByTestId("market-recorder-card")).toHaveCount(0);
    await expect(dataHub).not.toContainText("API Quotas & Spend Limits");
    await expect(dataHub).not.toContainText("Trading API");
    await expect(
      dataHub.getByTestId("data-hub-restore-defaults-btn"),
    ).toBeVisible();
    await expect(dataHub.getByTestId("plugin-telemetry-card")).toBeVisible();

    await dataHub.getByTestId("data-hub-tab-ai").click();
    await expect(dataHub).not.toContainText("API Quotas & Spend Limits");
    await expect(dataHub.getByTestId("ai-provider-inline-quota")).toBeVisible();

    await dataHub.getByTestId("data-hub-tab-macro").click();
    await expect(
      dataHub.getByTestId("news-fetch-telemetry-card"),
    ).toBeVisible();
    await expect(dataHub.getByTestId("data-macro-quotas-card")).toHaveCount(0);
    await dataHub.getByRole("tab", { name: "AI & APIs" }).click();
    await expect(dataHub.getByTestId("data-macro-quotas-card")).toBeVisible();

    await dataHub.getByTestId("data-hub-tab-storage").click();
    await expect(dataHub.getByTestId("data-storage-panel")).toBeVisible();
    await expect(dataHub.getByTestId("storage-scan-gaps-btn")).toBeVisible();
    await expect(dataHub.getByTestId("data-hub-upload-csv-btn")).toBeVisible();

    await page.goto(`${url}/#wallets/solana`);
    await expect(walletsSubbar).toBeVisible();

    // Subbar removed redundant Data & APIs icon and consolidated Batch / Address Book / Export CSV under labeled Tools menu.
    await expect(page.getByTestId("wallets-data-apis-btn")).toHaveCount(0);
    await walletsSubbar
      .getByRole("button", { name: "Wallet tools", exact: true })
      .click();
    await expect(
      page.getByRole("menuitem", { name: "Batch Ops & Rent Reclaim" }),
    ).toBeVisible();
    await expect(
      page.getByRole("menuitem", { name: "Address Book" }),
    ).toBeVisible();
    await page.keyboard.press("Escape");

    // Verify #data/solana directly with Solana DEX providers & inline Usage & Limits.
    await page.goto(`${url}/#data/solana`);
    await expect(dataHub).toBeVisible();
    await expect(dataHub.getByTestId("data-hub-tab-solana")).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await expect(dataHub).toContainText("Birdeye");
    await expect(dataHub).not.toContainText("Trading API");
    await expect(dataHub.getByTestId("data-solana-quotas-card")).toBeVisible();
    await page.goto(`${url}/#wallets/solana`);
    await expect(walletsSubbar).toBeVisible();

    // Select Main Trader (Mining Alpha hides Bridge/Swap under strict isolation) and verify separate Bridge, Send & Receive modals.
    await page.locator(".wt-wlist").getByText("Main Trader").click();
    await page.getByRole("button", { name: "Bridge", exact: true }).click();
    const bridgeDlg = page.getByRole("dialog", { name: /^Bridge · / });
    await expect(bridgeDlg).toBeVisible();
    await expect(bridgeDlg).not.toContainText("Private Send");
    await expect(bridgeDlg).not.toContainText("Review transfer");
    await expect(bridgeDlg.getByLabel("Destination Chain")).toContainText(
      "Zcash (ZEC · Zodl)",
    );
    await expect(bridgeDlg.getByLabel("Destination Chain")).toContainText(
      "Bitcoin (BTC)",
    );
    await bridgeDlg.getByLabel("Amount").fill("0.5");
    await bridgeDlg
      .getByLabel("Destination 0x Address")
      .fill("0x1111111111111111111111111111111111111111");
    await bridgeDlg
      .getByRole("button", { name: "Get Bridge Quote", exact: true })
      .click();
    await expect(bridgeDlg).toContainText("NEAR Intents", { timeout: 15_000 });
    await expect(bridgeDlg).toContainText("Arbitrum USDC", { timeout: 15_000 });
    await bridgeDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    await page.getByRole("button", { name: "Send", exact: true }).click();
    const sendDlg = page.getByRole("dialog", { name: /^Send · / });
    await expect(sendDlg).toBeVisible();
    await expect(sendDlg.locator("select.wt-wallet-select")).toBeVisible();
    await sendDlg.getByLabel(/Private Send/i).check();
    await expect(sendDlg.locator(".wt-pal-label")).toContainText(
      "Private Send",
    );
    await expect(sendDlg.locator(".wt-pal-label")).not.toContainText("NEAR");
    await expect(sendDlg).toContainText("NEAR Intents");
    await expect(sendDlg).not.toContainText("RocketX");
    await sendDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    await page.getByRole("button", { name: "Receive", exact: true }).click();
    const receiveDlg = page.getByRole("dialog", { name: /^Receive · / });
    await expect(receiveDlg).toBeVisible();
    await expect(
      receiveDlg.getByRole("tab", { name: "Direct Address", selected: true }),
    ).toBeVisible();
    await receiveDlg.getByRole("tab", { name: /Private Deposit/ }).click();
    await expect(receiveDlg.getByLabel("Fund From")).toContainText(
      "Zcash (ZEC · Zodl / Zashi)",
    );
    await expect(
      receiveDlg.getByRole("button", {
        name: "Generate Deposit Address",
        exact: true,
      }),
    ).toBeVisible();
    await receiveDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    // Watch tab: batch .txt import (Solana + EVM), Check Now & Automate handoff to #tasks.
    await walletsSubbar.getByRole("tab", { name: /Watch/ }).click();
    await expect(
      page.getByRole("tab", { name: "Watchlist", selected: true }),
    ).toBeVisible();
    await expect(page.getByLabel("Chain filter")).toContainText("Hyperliquid");
    await page
      .getByRole("button", { name: "Batch Import (.txt)", exact: true })
      .first()
      .click();
    const batchWatchDlg = page.getByRole("dialog", {
      name: "Batch Import Watchlist (.txt)",
    });
    await batchWatchDlg
      .getByLabel("Addresses (one per line)")
      .fill(
        "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp, Whale Sol\n0x1111111111111111111111111111111111111111 # Treasury EVM\nhyperliquid,0x2222222222222222222222222222222222222222,HL Whale",
      );
    await batchWatchDlg
      .getByRole("button", { name: "Import Addresses", exact: true })
      .click();
    await expect(batchWatchDlg).toBeHidden();
    await expect(page.locator(".wt-watch-table-wrap")).toContainText(
      "Whale Sol",
    );
    await expect(page.locator(".wt-watch-table-wrap")).toContainText(
      "Treasury EVM",
    );
    await expect(page.locator(".wt-watch-table-wrap")).toContainText(
      "HL Whale",
    );
    await page
      .getByLabel("Auto-check cadence", { exact: true })
      .selectOption("60");
    await page.getByRole("button", { name: "Check Now", exact: true }).click();
    await expect(page.locator(".wt-watch-table-wrap")).toContainText("2.5000", {
      timeout: 15_000,
    });
    await expect(page.locator(".wt-watch-table-wrap")).toContainText("USDC");
    await expect(page.locator(".wt-watch-table-wrap")).toContainText(
      /perp positions|open:/,
    );
    await page
      .getByRole("button", { name: "Automate", exact: true })
      .first()
      .click();
    const watchTaskDlg = page.getByRole("dialog", { name: "New Task" });
    await expect(watchTaskDlg).toBeVisible();
    await expect(watchTaskDlg.getByLabel("Event topic")).toHaveValue(
      "wallet.watch.activity",
    );
    await watchTaskDlg
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();

    await page.evaluate(() => {
      window.location.hash = "#wallets/watch";
    });
    await expect(page.locator(".wt-watch-table-wrap")).toBeVisible();

    // Wave 6 OSINT: clicking a watched wallet opens Wallet Sleuth Bubble Flow & Activity,
    // Token Bubble Map saves tokens & tags to Watchlist cleanly, and Dust filters work live.
    await page
      .locator(".wt-watch-table-wrap")
      .getByRole("button", { name: "Sleuth Whale Sol", exact: true })
      .click();
    await expect(page.locator(".wt-osint-root")).toContainText(
      "Binance Hot Wallet",
    );
    await expect(page.locator(".wt-osint-root")).toContainText(
      "Received 85.0000 SOL",
    );
    await expect(
      page.locator("svg.wt-bubble-svg circle.wt-bubble-disc").first(),
    ).toBeVisible();
    await expect(page.locator(".wt-osint-root")).toContainText(
      "On-Chain Activity",
    );
    await expect(page.locator(".wt-osint-root")).not.toContainText("Credits");
    await expect(page.locator(".wt-osint-root")).not.toContainText("Devnet");
    await page
      .getByRole("button", { name: "Hide dust (< 0.05 SOL)", exact: true })
      .click();

    await page
      .getByLabel("Address or token mint")
      .fill("EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v");
    await page.getByLabel("Scan mode").selectOption("token");
    await page.getByRole("button", { name: "Inspect", exact: true }).click();
    await expect(page.locator(".wt-osint-root")).toContainText("Top 10 Held");
    await expect(page.locator(".wt-osint-root")).toContainText(
      "Connected Clusters",
    );
    await expect(page.locator(".wt-osint-root")).toContainText("Raydium AMM");
    await expect(
      page.locator("svg.wt-bubble-svg circle.wt-bubble-disc").first(),
    ).toBeVisible();
    await page
      .getByRole("button", { name: "Watch Token", exact: true })
      .click();
    await expect(
      page.getByRole("button", { name: "Watching", exact: true }),
    ).toBeVisible();
    await page
      .locator(".wt-osint-root")
      .getByRole("button", { name: "Sleuth", exact: true })
      .nth(1)
      .click();
    await expect(page.locator(".wt-osint-root")).toContainText(
      "On-Chain Activity",
    );

    await page.evaluate(() => {
      window.location.hash = "#wallets/solana";
    });
    await expect(
      walletsSubbar.getByRole("tab", { name: /^Solana / }),
    ).toHaveAttribute("aria-selected", "true");
    await expect(
      page.getByRole("button", { name: "Reclaim Rent", exact: true }).first(),
    ).toBeVisible();

    // Zero horizontal overflow across 3-column desktop viewport.
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);
  } finally {
    await rpcStub.close();
  }
});

test("M3.3 isolated daemon posture & HD SLIP-0010 cluster derive, backup, and import UI flow", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const rpcStub = await startSolanaRpcStub();
  try {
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

    const confirmDialog = page.getByRole("dialog", {
      name: "Owner Confirmation",
      exact: true,
    });

    // Configure Default RPC against local stub before creating HD cluster.
    const walletsSubbar = page.locator(".wt-wallets-subbar");
    await walletsSubbar
      .getByRole("button", { name: "Default RPC", exact: true })
      .click();
    const globalRpcDialog = page.getByRole("dialog", {
      name: "Default RPC",
      exact: true,
    });
    await globalRpcDialog
      .getByLabel("RPC URL", { exact: true })
      .fill(rpcStub.baseUrl);
    await globalRpcDialog
      .getByRole("button", { name: "Save for all wallets", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(globalRpcDialog).toBeHidden();

    // Verify isolated daemon-mode Custody V2 posture & audit chain.
    const posture = await page.evaluate(async () => {
      const raw = (
        sessionStorage.getItem("fased.core.session.v1") || ""
      ).trim();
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
      const res = await fetch("/api/v1/wallets", { headers });
      return res.json();
    });
    expect(posture.socketReady).toBe(true);
    expect(posture.security?.processIsolated).toBe(true);
    expect(posture.auditChainVerified).toBe(true);

    await page.getByRole("button", { name: "New", exact: true }).click();
    const addDialogCluster = page.getByRole("dialog", {
      name: "Add Wallet",
      exact: true,
    });
    await addDialogCluster
      .getByRole("tab", { name: "Cluster", exact: true })
      .click();
    await addDialogCluster
      .getByRole("button", { name: "Create Wallet Cluster", exact: true })
      .click();
    const clusterDialog = page.getByRole("dialog", {
      name: "Create Wallet Cluster",
      exact: true,
    });
    await expect(clusterDialog).toBeVisible();
    await clusterDialog.getByLabel("Cluster name").fill("E2E Swarm");
    await clusterDialog.getByLabel("Wallets (2-25)").fill("2");
    await clusterDialog
      .getByRole("button", { name: "Create cluster", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(clusterDialog).toBeHidden();

    const clusterRow = page.locator(".wt-wlist button.wt-wcluster-row", {
      hasText: "E2E Swarm",
    });
    await expect(clusterRow).toBeVisible();
    await clusterRow.click();
    await expect(page.locator(".wt-whero-id")).toContainText("2 wallets");
    await page.getByRole("button", { name: "Derive", exact: true }).click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(page.locator(".wt-whero-id")).toContainText("3 wallets");

    await page.getByRole("button", { name: "Backup", exact: true }).click();
    const hdBackupDialog = page.getByRole("dialog", {
      name: "Cluster Recovery Backup",
      exact: true,
    });
    await expect(hdBackupDialog).toBeVisible();
    await hdBackupDialog
      .getByLabel("Backup passphrase (min 12 chars)")
      .fill("hd-e2e-passphrase-2026");
    await hdBackupDialog
      .getByLabel("Confirm passphrase")
      .fill("hd-e2e-passphrase-2026");
    await hdBackupDialog
      .getByRole("button", { name: "Export encrypted HD backup", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(hdBackupDialog).toContainText("Fingerprint");
    const exportedJson = await hdBackupDialog
      .getByLabel("Encrypted cluster recovery archive")
      .inputValue();
    expect(exportedJson).toContain("ciphertext");
    await hdBackupDialog
      .getByRole("button", { name: "Close dialog", exact: true })
      .click();
    await expect(hdBackupDialog).toBeHidden();

    // Import into a brand-new empty vault to prove deterministic cross-vault SLIP-0010 recovery.
    await stop();
    await rm(dir, { recursive: true, force: true });
    await mkdir(dir, { recursive: true, mode: 0o700 });
    await start();

    await page.goto(url);
    const claim2 = JSON.parse(
      await readFile(join(dir, "claim-code.json"), "utf8"),
    );
    await openOwnerSetup(page, claim2.code);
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

    await walletsSubbar
      .getByRole("button", { name: "Default RPC", exact: true })
      .click();
    await globalRpcDialog
      .getByLabel("RPC URL", { exact: true })
      .fill(rpcStub.baseUrl);
    await globalRpcDialog
      .getByRole("button", { name: "Save for all wallets", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(globalRpcDialog).toBeHidden();

    await page.getByRole("button", { name: "New", exact: true }).click();
    await addDialogCluster
      .getByRole("tab", { name: "Cluster", exact: true })
      .click();
    await addDialogCluster
      .getByRole("button", { name: "Import Cluster", exact: true })
      .click();
    const hdImportDialog = page.getByRole("dialog", {
      name: "Import Cluster",
      exact: true,
    });
    await expect(hdImportDialog).toBeVisible();
    await hdImportDialog.getByLabel("HD recovery JSON").fill(exportedJson);
    await hdImportDialog.getByLabel("Cluster name").fill("Restored E2E Swarm");
    await hdImportDialog.getByLabel("Wallets (1-25)").fill("3");
    await hdImportDialog
      .getByLabel("Recovery passphrase")
      .fill("hd-e2e-passphrase-2026");
    await hdImportDialog
      .getByRole("button", { name: "Restore Cluster", exact: true })
      .click();
    await expect(confirmDialog).toBeVisible();
    await confirmDialog
      .getByLabel("Owner password", { exact: true })
      .fill(fixturePassword);
    await confirmDialog
      .getByRole("button", { name: "Confirm", exact: true })
      .click();
    await expect(confirmDialog).toBeHidden();
    await expect(hdImportDialog).toBeHidden();
    const restoredRow = page.locator(".wt-wlist button.wt-wcluster-row", {
      hasText: "Restored E2E Swarm",
    });
    await expect(restoredRow).toBeVisible();
    await restoredRow.click();
    await expect(
      page.getByRole("button", { name: "Distribute SOL", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Consolidate to Vault", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "Reclaim Rent", exact: true }),
    ).toBeVisible();
    await expect(
      page.getByRole("heading", { name: "Cluster Wallets" }),
    ).toBeVisible();
  } finally {
    await rpcStub.close();
  }
});

test("PR 5H.2 Lighter API wallet onboarding, L1 lookup, key registration, rotation & step-up removal", async ({
  page,
  isMobile,
}) => {
  test.setTimeout(60_000);
  const consoleErrors: string[] = [];
  page.on("pageerror", (err) => consoleErrors.push(err.message));
  page.on("console", (msg) => {
    if (
      msg.type() === "error" &&
      !msg.text().includes("status of 403 (Forbidden)")
    ) {
      consoleErrors.push(msg.text());
    }
  });

  let registeredOnMock = false;
  let lastCreatedAccount: Record<string, unknown> | null = null;
  await page.route(
    "**/api/v1/wallets/venues/lighter/lookup*",
    async (route) => {
      const u = new URL(route.request().url());
      const l1Address = u.searchParams.get("l1Address") || "";
      const network = u.searchParams.get("network") || "testnet";
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          network,
          chainId: network === "testnet" ? 300 : 304,
          l1Address,
          subAccounts: [
            {
              index: 141,
              accountType: 0,
              l1Address,
              collateralUsd: 10000,
              availableBalanceUsd: 9250,
              status: 1,
            },
          ],
        }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/*/lighter/nonce*",
    async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          network: "testnet",
          accountIndex: 141,
          apiKeyIndex: 3,
          nextNonce: registeredOnMock ? 1 : 0,
          registeredOnchain: registeredOnMock,
          apiKeys: registeredOnMock
            ? [
                {
                  accountIndex: 141,
                  apiKeyIndex: 3,
                  nonce: 1,
                  publicKey: String(
                    lastCreatedAccount?.lighterPublicKeyHex || "",
                  ),
                  keyType: 0,
                },
              ]
            : [],
        }),
      });
    },
  );
  await page.route(
    "**/api/v1/wallets/venues/*/lighter/register-key",
    async (route) => {
      const stepUpHeader = route.request().headers()["x-fased-step-up"];
      if (!stepUpHeader) {
        // Let real Core compute and return the real digest-bound 403 step_up_required challenge!
        await route.continue();
        return;
      }
      registeredOnMock = true;
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          account: {
            ...(lastCreatedAccount || {}),
            lighterKeyRegistered: true,
            lighterNextNonce: 1,
          },
          submitted: true,
          registered: true,
          txHash: "0xlighter_e2e_tx8",
          txType: 8,
          nonce: 0,
          message:
            "Lighter API key #3 registered on testnet with local EVM wallet",
        }),
      });
    },
  );
  await page.route("**/api/v1/wallets/venues/*/test", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        account: {
          ...(lastCreatedAccount || {}),
          lighterKeyRegistered: registeredOnMock,
          accountValueUsd: 10000,
          withdrawableUsd: 9250,
          lastConnectionOk: true,
        },
        probe: {
          ok: true,
          venue: "lighter",
          environment: "testnet",
          latencyMs: 12,
          equityUsd: 10000,
          availableUsd: 9250,
          message:
            "Connected to Lighter (testnet) in 12ms · Acct #141 · Key #3 registered · Nonce 1",
        },
      }),
    });
  });
  page.on("response", async (resp) => {
    if (
      resp.request().method() === "POST" &&
      resp.url().endsWith("/api/v1/wallets/venues") &&
      resp.status() === 201
    ) {
      const json = (await resp.json().catch(() => null)) as {
        account?: Record<string, unknown>;
      } | null;
      if (json?.account) lastCreatedAccount = json.account;
    }
  });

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

  const confirmStepUp = async () => {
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
    await expect(confirmDialog).toBeHidden();
  };

  // 1. Create a local Custody V2 EVM wallet so Register API Key executes atomic local L1 personal_sign.
  await page.goto(url + "/#wallets/evm");
  await page
    .getByRole("button", { name: "Create EVM Wallet", exact: true })
    .click();
  const evmDlg = page.getByRole("dialog", {
    name: "Add EVM Wallet",
    exact: true,
  });
  await expect(evmDlg).toBeVisible();
  await evmDlg.getByLabel("Wallet name").fill("Lighter L1 Signer");
  await evmDlg
    .getByRole("button", { name: "Create EVM Wallet", exact: true })
    .click();
  await expect(evmDlg).toBeHidden();
  await expect(page.locator(".wt-wlist")).toContainText("Lighter L1 Signer");

  const localEvmAddr =
    (await page
      .locator(".wt-whero-addr-row .wt-waddr-btn")
      .first()
      .getAttribute("data-tooltip")) ?? "";
  expect(localEvmAddr).toMatch(/^0x[0-9a-fA-F]{40}$/);

  // 2. Open #wallets/api and connect a Lighter Testnet API wallet with L1 lookup + Vault key generation.
  await page
    .locator(".wt-wallets-subbar")
    .getByRole("tab", { name: /^API Wallets / })
    .click();
  await page.getByTestId("api-connect-lighter-btn").click();
  const ltrDlg = page.getByRole("dialog", {
    name: "Connect Lighter API Wallet",
    exact: true,
  });
  await expect(ltrDlg).toBeVisible();
  await expect(ltrDlg.getByTestId("api-venue-lighter")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await ltrDlg.getByLabel("Account name").fill("Lighter Testnet E2E");
  await ltrDlg.getByTestId("lighter-network-testnet").click();
  await expect(ltrDlg.getByTestId("lighter-key-mode-generate")).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await ltrDlg.getByLabel("Main 0x address").fill(localEvmAddr);
  await ltrDlg.getByTestId("lighter-lookup-btn").click();
  await expect(ltrDlg.getByTestId("lighter-discovered-accounts")).toContainText(
    "#141",
  );
  await expect(ltrDlg.getByTestId("lighter-account-index-input")).toHaveValue(
    "141",
  );
  await ltrDlg
    .getByRole("button", { name: "Connect API wallet", exact: true })
    .click();
  await confirmStepUp();
  await expect(ltrDlg).toBeHidden();

  await expect(page.locator(".wt-venue-panel")).toContainText(
    "Lighter Testnet E2E",
  );
  await expect(page.getByTestId("lighter-pubkey-copy")).toBeVisible();
  await expect(page.getByTestId("lighter-reg-status")).toContainText(
    "Unregistered",
  );

  // 3. Register API Key (Tx 8) with local Custody V2 EVM L1 signer via digest-bound step-up!
  await page.getByTestId("lighter-register-key-btn").click();
  await confirmStepUp();
  await expect(page.getByTestId("lighter-reg-status")).toContainText(
    "Registered",
  );

  // 4. Test & Sync live connection.
  await page.getByTestId("lighter-test-btn").click();
  await expect(
    page.locator(".f-ntf-toast").filter({ hasText: "Lighter" }).first(),
  ).toBeVisible();

  // 5. Rotate L2 key (resets registered status cleanly with step-up).
  const initialPubText = await page
    .getByTestId("lighter-pubkey-copy")
    .innerText();
  await page.getByTestId("lighter-rotate-key-btn").click();
  await confirmStepUp();
  await expect(
    page.locator(".f-ntf-toast").filter({ hasText: "Rotated" }).first(),
  ).toBeVisible();
  const rotatedPubText = await page
    .getByTestId("lighter-pubkey-copy")
    .innerText();
  expect(rotatedPubText).not.toBe(initialPubText);

  // 6. Save policy limits & remove wallet via step-up.
  if (isMobile) {
    await page
      .getByRole("tab", { name: "Limits & Safety", exact: true })
      .click();
  }
  await page.getByRole("button", { name: "Save limits", exact: true }).click();
  await confirmStepUp();
  await expect(
    page.locator(".f-ntf-toast").filter({ hasText: "Limits saved" }).first(),
  ).toBeVisible();

  await page.getByRole("button", { name: "Remove", exact: true }).click();
  await page
    .getByRole("button", { name: "Confirm remove", exact: true })
    .click();
  await confirmStepUp();
  await expect(page.locator(".wt-wlist-empty")).toContainText(
    "No API wallets yet",
  );

  expect(consoleErrors).toEqual([]);
});
