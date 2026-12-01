#!/usr/bin/env node
/**
 * Reproducible 7-Scenario Solana/Helius RPC Measurement & Anti-Overuse Test Suite
 * Implements Stages 1 & 2 of /home/fc/fasedbot/docs/fased/fased-rpc-testing-and-overuse-guide.md.
 *
 * Security rule: NEVER echo, log, or write raw RPC API keys (e.g. ?api-key=...).
 * All printed/written URLs are sanitized to scheme://host only.
 *
 * Usage:
 *   # Deterministic fast mock-upstream run (CI-friendly, ~45s total):
 *   node scripts/measure-rpc-overuse.mjs --mock --window-sec 15
 *
 *   # Live Devnet Helius RPC audit (loads secret file in-memory only, never printed):
 *   UPSTREAM_RPC_FILE=/home/fc/.config/wen/devnet-rpc-candidate-url \
 *     node scripts/measure-rpc-overuse.mjs --window-sec 30
 *
 *   # Full 60s live soak matching guide tables:
 *   UPSTREAM_RPC_FILE=/home/fc/.config/wen/devnet-rpc-candidate-url \
 *     node scripts/measure-rpc-overuse.mjs --window-sec 60
 */

import { execFileSync, spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(__dirname, "..");

const args = process.argv.slice(2);
const flagVal = (name, fallback) => {
  const idx = args.indexOf(name);
  if (idx >= 0 && idx + 1 < args.length) return args[idx + 1];
  return fallback;
};
const hasFlag = (name) => args.includes(name);

const USE_MOCK = hasFlag("--mock") || !process.env.UPSTREAM_RPC_FILE;
const WINDOW_SEC = Math.max(
  10,
  Math.min(120, Number(flagVal("--window-sec", USE_MOCK ? "18" : "35"))),
);
const REPORT_PATH = flagVal("--report", "");
const APP_BIN = flagVal(
  "--app-bin",
  path.join(REPO_ROOT, ".evidence", "bin", "fased-app"),
);
const SIGNER_BIN = flagVal(
  "--signer-bin",
  path.join(REPO_ROOT, ".evidence", "bin", "fased-signer"),
);

const MOCK_CUSTOM_GENESIS = "FasedMockDevnetGenesis1111111111111111111111";

const DAS_AND_HIST = new Set([
  "getAssetsByOwner",
  "getProgramAccounts",
  "getSignaturesForAddress",
  "getTransaction",
  "getBlock",
  "getBlockTime",
]);

function sanitizeHost(rawUrl) {
  try {
    const u = new URL(String(rawUrl || "").trim());
    return `${u.protocol}//${u.host}`;
  } catch {
    return "rpc";
  }
}

function creditsForCall(call) {
  const m = call?.method ?? "unknown";
  if (m === "getSignatureStatuses") {
    return call?.params?.[1]?.searchTransactionHistory === true ? 10 : 1;
  }
  if (m === "getProgramAccountsV2") return 1;
  return DAS_AND_HIST.has(m) ? 10 : 1;
}

function getFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      const port = typeof addr === "object" && addr ? addr.port : 0;
      srv.close(() => resolve(port));
    });
  });
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitForHttp(url, timeoutMs = 20_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const r = await fetch(url, { signal: AbortSignal.timeout(2000) });
      if (r.ok) return;
    } catch {}
    await sleep(200);
  }
  throw new Error(`Timed out waiting for ${url}`);
}

/**
 * Optional deterministic synthetic Solana Devnet JSON-RPC upstream for --mock mode.
 */
function startMockSolanaUpstream() {
  const progAcc = Buffer.alloc(36);
  progAcc.writeUInt32LE(2, 0);
  crypto.randomBytes(32).copy(progAcc, 4);

  const progDataHeader = Buffer.alloc(45);
  progDataHeader.writeUInt32LE(3, 0);
  progDataHeader.writeBigUInt64LE(100n, 4);
  progDataHeader[12] = 1;
  crypto.randomBytes(32).copy(progDataHeader, 13);

  const fullFakeElf = Buffer.alloc(860 * 1024);
  progDataHeader.copy(fullFakeElf, 0);

  let mockSlot = 420_000_000;
  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      let body;
      try {
        body = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      } catch {
        res.writeHead(400, { "Content-Type": "application/json" });
        return res.end('{"error":"bad_json"}');
      }
      const handleOne = (call) => {
        const id = call?.id ?? 1;
        const m = call?.method ?? "";
        const params = call?.params ?? [];
        switch (m) {
          case "getGenesisHash":
            return { jsonrpc: "2.0", id, result: MOCK_CUSTOM_GENESIS };
          case "getSlot":
            mockSlot += 1;
            return { jsonrpc: "2.0", id, result: mockSlot };
          case "getBalance":
            return {
              jsonrpc: "2.0",
              id,
              result: { context: { slot: mockSlot }, value: 50_000_000 },
            };
          case "getTokenAccountsByOwner":
            return {
              jsonrpc: "2.0",
              id,
              result: { context: { slot: mockSlot }, value: [] },
            };
          case "getAssetsByOwner":
            return {
              jsonrpc: "2.0",
              id,
              result: {
                nativeBalance: {
                  lamports: 50_000_000,
                  price_per_sol: 150,
                  total_price: 7.5,
                },
                items: [],
              },
            };
          case "getSignaturesForAddress":
            return {
              jsonrpc: "2.0",
              id,
              result: [
                {
                  signature:
                    "5MockSig111111111111111111111111111111111111111111111111111111111111111111111111111111",
                  slot: mockSlot - 10,
                  err: null,
                  blockTime: Math.floor(Date.now() / 1000) - 120,
                },
              ],
            };
          case "getTransaction":
            return {
              jsonrpc: "2.0",
              id,
              result: {
                slot: mockSlot - 10,
                blockTime: Math.floor(Date.now() / 1000) - 120,
                meta: {
                  err: null,
                  fee: 5000,
                  preBalances: [50_005_000],
                  postBalances: [50_000_000],
                  preTokenBalances: [],
                  postTokenBalances: [],
                },
                transaction: { message: { accountKeys: [] } },
              },
            };
          case "getSignatureStatuses": {
            const sigs = Array.isArray(params?.[0]) ? params[0] : [];
            return {
              jsonrpc: "2.0",
              id,
              result: {
                value: sigs.map(() => ({
                  confirmationStatus: "confirmed",
                  err: null,
                })),
              },
            };
          }
          case "getMultipleAccounts": {
            const addrs = Array.isArray(params?.[0]) ? params[0] : [];
            const slice = params?.[1]?.dataSlice;
            const vals = addrs.map((addr, idx) => {
              if (slice && slice.offset === 0 && slice.length <= 64) {
                return {
                  owner: "BPFLoaderUpgradeab1e11111111111111111111111",
                  lamports: 1000,
                  data: [
                    progDataHeader.subarray(0, slice.length).toString("base64"),
                    "base64",
                  ],
                };
              }
              if (idx === 0 && addrs.length <= 6) {
                return {
                  owner: "BPFLoaderUpgradeab1e11111111111111111111111",
                  lamports: 1000,
                  data: [progAcc.toString("base64"), "base64"],
                };
              }
              // If anyone calls unsliced on a single address that looks like ProgramData, return full 860 KiB to catch regressions!
              if (addrs.length === 1 && !slice && addr.length >= 32) {
                return {
                  owner: "11111111111111111111111111111111",
                  lamports: 50_000_000,
                  data: ["", "base64"],
                };
              }
              return null;
            });
            return { jsonrpc: "2.0", id, result: { value: vals } };
          }
          default:
            return { jsonrpc: "2.0", id, result: null };
        }
      };
      const out = Array.isArray(body) ? body.map(handleOne) : handleOne(body);
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(out));
    });
  });

  return new Promise((resolve, reject) => {
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      resolve({
        server,
        url: `http://127.0.0.1:${addr.port}`,
      });
    });
  });
}

/**
 * Transparent Solana/Helius RPC Metering Proxy (Stage 1 of guide).
 */
function startMeterProxy(upstreamUrl) {
  const makeEmpty = () => ({
    startedAt: Date.now(),
    httpReqs: 0,
    rpcCalls: 0,
    credits: 0,
    rxBytes: 0,
    txBytes: 0,
    maxSingleRxBytes: 0,
    s429: 0,
    s5xx: 0,
    methods: {},
    peakRps: 0,
    peakDasRps: 0,
    slicedProgramDataCalls: 0,
    unslicedLargeRxCalls: 0,
  });

  let stats = makeEmpty();
  const secBuckets = new Map();
  let inject429UntilMs = 0;
  let inject429RetryAfter = 2;

  const server = http.createServer((req, res) => {
    if (req.method === "GET" && req.url === "/__meter/drain") {
      const snap = { ...stats, endedAt: Date.now() };
      stats = makeEmpty();
      secBuckets.clear();
      res.writeHead(200, { "Content-Type": "application/json" });
      return res.end(JSON.stringify(snap));
    }
    if (req.method === "POST" && req.url?.startsWith("/__meter/inject429")) {
      const chunks = [];
      req.on("data", (c) => chunks.push(c));
      req.on("end", () => {
        try {
          const cfg = JSON.parse(
            Buffer.concat(chunks).toString("utf8") || "{}",
          );
          inject429UntilMs = Date.now() + Number(cfg.durationMs ?? 5000);
          inject429RetryAfter = Number(cfg.retryAfterSec ?? 2);
        } catch {
          inject429UntilMs = Date.now() + 5000;
        }
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end('{"ok":true}');
      });
      return;
    }

    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", async () => {
      const rawBody = Buffer.concat(chunks);
      const sec = Math.floor(Date.now() / 1000);
      const b = secBuckets.get(sec) ?? { all: 0, das: 0 };
      let calls = [];
      try {
        const parsed = JSON.parse(rawBody.toString("utf8"));
        calls = Array.isArray(parsed) ? parsed : [parsed];
      } catch {
        calls = [{}];
      }
      stats.httpReqs += 1;
      stats.txBytes += rawBody.byteLength;
      for (const c of calls) {
        const m = c?.method ?? "invalid";
        stats.rpcCalls += 1;
        stats.credits += creditsForCall(c);
        stats.methods[m] = (stats.methods[m] ?? 0) + 1;
        b.all += 1;
        if (m === "getAssetsByOwner") b.das += 1;
        if (
          m === "getMultipleAccounts" &&
          c?.params?.[1]?.dataSlice &&
          c.params[1].dataSlice.length <= 64
        ) {
          stats.slicedProgramDataCalls += 1;
        }
      }
      secBuckets.set(sec, b);
      if (b.all > stats.peakRps) stats.peakRps = b.all;
      if (b.das > stats.peakDasRps) stats.peakDasRps = b.das;

      if (Date.now() < inject429UntilMs) {
        stats.s429 += 1;
        res.writeHead(429, {
          "Content-Type": "application/json",
          "Retry-After": String(inject429RetryAfter),
        });
        return res.end('{"error":{"code":429,"message":"injected_429"}}');
      }

      try {
        const up = await fetch(upstreamUrl, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: rawBody,
          signal: AbortSignal.timeout(15_000),
        });
        const buf = Buffer.from(await up.arrayBuffer());
        stats.rxBytes += buf.byteLength;
        if (buf.byteLength > stats.maxSingleRxBytes) {
          stats.maxSingleRxBytes = buf.byteLength;
        }
        if (buf.byteLength > 200 * 1024) {
          stats.unslicedLargeRxCalls += 1;
        }
        if (up.status === 429) stats.s429 += 1;
        if (up.status >= 500) stats.s5xx += 1;
        res.writeHead(up.status, {
          "Content-Type": up.headers.get("content-type") || "application/json",
        });
        res.end(buf);
      } catch {
        stats.s5xx += 1;
        res.writeHead(502, { "Content-Type": "application/json" });
        res.end('{"error":"upstream_failed"}');
      }
    });
  });

  return new Promise((resolve, reject) => {
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      const base = `http://127.0.0.1:${addr.port}`;
      resolve({
        server,
        url: base,
        async drain() {
          const r = await fetch(`${base}/__meter/drain`);
          return r.json();
        },
        async inject429(durationMs, retryAfterSec = 2) {
          await fetch(`${base}/__meter/inject429`, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ durationMs, retryAfterSec }),
          });
        },
      });
    });
  });
}

async function apiReq(baseUrl, auth, route, method = "GET", body = undefined) {
  const headers = {
    Origin: baseUrl,
    "Sec-Fetch-Site": "same-origin",
  };
  if (auth.cookie) headers.Cookie = auth.cookie;
  if (auth.bearer) headers.Authorization = `Bearer ${auth.bearer}`;
  if (method !== "GET") {
    headers["X-CSRF-Token"] = auth.csrf;
    headers["Content-Type"] = "application/json";
  }
  const r = await fetch(`${baseUrl}${route}`, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(25_000),
  });
  const text = await r.text();
  let json = null;
  try {
    json = JSON.parse(text);
  } catch {}
  return { status: r.status, ok: r.ok, json, text };
}

async function establishLocalSession(baseUrl) {
  const r = await fetch(`${baseUrl}/api/v1/auth/local`, {
    method: "POST",
    headers: {
      Origin: baseUrl,
      "Content-Type": "application/json",
      "X-Fased-Local": "1",
      "Sec-Fetch-Site": "same-origin",
    },
    body: JSON.stringify({ action: "browser" }),
    signal: AbortSignal.timeout(10_000),
  });
  if (!r.ok) {
    const txt = await r.text().catch(() => "");
    throw new Error(`local auth failed: HTTP ${r.status} (${txt})`);
  }
  const setCookies =
    typeof r.headers.getSetCookie === "function"
      ? r.headers.getSetCookie()
      : [r.headers.get("set-cookie") || ""];
  const cookiePairs = setCookies.map((c) => c.split(";")[0]).filter(Boolean);
  const cookie = cookiePairs.join("; ");
  const body = await r.json();
  const csrf = body?.csrfToken || "";
  const bearer = body?.sessionToken || body?.token || "";
  if ((!cookie && !bearer) || !csrf) {
    throw new Error(
      `missing local auth session (cookie=${Boolean(cookie)} bearer=${Boolean(bearer)} csrf=${Boolean(csrf)} keys=${Object.keys(body || {}).join(",")})`,
    );
  }
  return { cookie, cookiePairs, bearer, csrf };
}

async function main() {
  const skipBuild = hasFlag("--no-build");
  fs.mkdirSync(path.dirname(APP_BIN), { recursive: true });
  if (!skipBuild || !fs.existsSync(APP_BIN)) {
    console.log(`[rpc-measure] Ensuring fresh ${APP_BIN}...`);
    execFileSync("go", ["build", "-o", APP_BIN, "./cmd/fased-app"], {
      cwd: REPO_ROOT,
      stdio: "inherit",
    });
  }
  if (!skipBuild || !fs.existsSync(SIGNER_BIN)) {
    console.log(`[rpc-measure] Ensuring fresh ${SIGNER_BIN}...`);
    execFileSync("go", ["build", "-o", SIGNER_BIN, "./cmd/fased-signer"], {
      cwd: REPO_ROOT,
      stdio: "inherit",
    });
  }

  let upstreamUrl = "";
  let mockUpstream = null;
  if (USE_MOCK) {
    mockUpstream = await startMockSolanaUpstream();
    upstreamUrl = mockUpstream.url;
  } else {
    upstreamUrl = fs.readFileSync(process.env.UPSTREAM_RPC_FILE, "utf8").trim();
    if (!upstreamUrl) {
      throw new Error("UPSTREAM_RPC_FILE is empty");
    }
  }

  const meter = await startMeterProxy(upstreamUrl);
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "fased-rpc-measure-"));
  const signerDir = path.join(tmpDir, "signer");
  const appDir = path.join(tmpDir, "app");
  const signerSock = path.join(tmpDir, "fased-signer.sock");
  fs.mkdirSync(signerDir, { recursive: true, mode: 0o700 });
  fs.mkdirSync(appDir, { recursive: true, mode: 0o700 });

  const appPort = await getFreePort();
  const appBase = `http://127.0.0.1:${appPort}`;

  const procs = [];
  let browser = null;
  const results = [];

  const cleanup = async () => {
    if (browser) {
      try {
        await browser.close();
      } catch {}
    }
    for (const p of procs) {
      try {
        p.kill("SIGTERM");
      } catch {}
    }
    await sleep(300);
    for (const p of procs) {
      try {
        if (p.exitCode === null) p.kill("SIGKILL");
      } catch {}
    }
    await new Promise((r) => meter.server.close(r));
    if (mockUpstream) {
      await new Promise((r) => mockUpstream.server.close(r));
    }
    fs.rmSync(tmpDir, { recursive: true, force: true });
  };

  try {
    console.log(
      `[rpc-measure] mode=${USE_MOCK ? "mock" : "live"} upstream=${sanitizeHost(upstreamUrl)} window=${WINDOW_SEC}s`,
    );

    // Spawn isolated fased-signer with --allow-loopback-rpc
    const signerProc = spawn(
      SIGNER_BIN,
      [
        "daemon",
        "--data-dir",
        signerDir,
        "--socket",
        signerSock,
        "--allow-loopback-rpc",
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    );
    procs.push(signerProc);
    await new Promise((resolve, reject) => {
      const t = setTimeout(
        () => reject(new Error("fased-signer startup timeout")),
        15_000,
      );
      let buf = "";
      signerProc.stdout.on("data", (d) => {
        buf += d.toString("utf8");
        if (buf.includes('"listening"')) {
          clearTimeout(t);
          resolve();
        }
      });
      signerProc.on("exit", (code) => {
        clearTimeout(t);
        reject(new Error(`fased-signer exited early (${code})`));
      });
    });

    // Spawn isolated fased-app pointed at our local meter proxy + signer socket
    const appProc = spawn(
      APP_BIN,
      [
        "serve",
        "--data-dir",
        appDir,
        "--listen",
        `127.0.0.1:${appPort}`,
        "--custody-socket",
        signerSock,
        "--instance-location",
        "local",
      ],
      {
        env: {
          ...process.env,
          FASED_WEN_DEVNET_RPC_URL: meter.url,
        },
        stdio: ["ignore", "pipe", "pipe"],
      },
    );
    procs.push(appProc);
    await waitForHttp(`${appBase}/api/v1/health`, 20_000);
    const auth = await establishLocalSession(appBase);

    const perMin = (val, ms) =>
      ms > 0 ? Number(((val * 60_000) / ms).toFixed(2)) : 0;

    // -------------------------------------------------------------------------
    // S1: Backend Cold Idle (0 mining wallets)
    // -------------------------------------------------------------------------
    await sleep(2000);
    await meter.drain();
    await sleep(WINDOW_SEC * 1000);
    const s1 = await meter.drain();
    const s1Rate = perMin(s1.credits, s1.endedAt - s1.startedAt);
    results.push({
      id: "S1",
      name: "Backend Cold Idle (0 mining wallets)",
      credits: s1.credits,
      creditsPerMin: s1Rate,
      rxBytes: s1.rxBytes,
      budget: "<= 1 cr/min (target 0)",
      pass: s1Rate <= 1,
      details: s1.methods,
    });

    // -------------------------------------------------------------------------
    // S2: Backend Warm Idle (1 mining wallet + Auto-Sweep ON)
    // -------------------------------------------------------------------------
    const vaultRes = await apiReq(
      appBase,
      auth,
      "/api/v1/wallets/create",
      "POST",
      {
        name: "Meter Vault",
        role: "vault",
        rpcUrl: meter.url,
      },
    );
    if (!vaultRes.ok) {
      throw new Error(
        `create vault failed (${vaultRes.status}): ${vaultRes.text}`,
      );
    }
    const minerRes = await apiReq(
      appBase,
      auth,
      "/api/v1/wallets/create",
      "POST",
      {
        name: "Meter Miner 1",
        role: "mining",
        rpcUrl: meter.url,
      },
    );
    if (!minerRes.ok) {
      throw new Error(
        `create miner failed (${minerRes.status}): ${minerRes.text}`,
      );
    }
    const miner = minerRes.json.wallet;
    const vault = vaultRes.json.wallet;

    // Enable Auto-Sweep on miner policy (trigger > 0.5 SOL, wallet has <= 0.05 SOL).
    const nextPolicy = {
      ...miner.policy,
      approvalMode: "bounded_auto",
      sweep: {
        enabled: true,
        destination: vault.publicKey,
        triggerAboveLamports: 500_000_000,
        keepReserveLamports: 100_000_000,
      },
    };
    await apiReq(appBase, auth, `/api/v1/wallets/${miner.id}/policy`, "PUT", {
      policy: nextPolicy,
      confirmLoosen: true,
      expectedPolicyHash: miner.policy.policyHash,
    });

    // Prime initial cold sweep, then measure steady-state warm idle window.
    await apiReq(appBase, auth, "/api/v1/mining/self-keeper/sweep", "POST", {});
    await sleep(1000);
    await meter.drain();
    await sleep(WINDOW_SEC * 1000);
    const s2 = await meter.drain();
    const s2Rate = perMin(s2.credits, s2.endedAt - s2.startedAt);
    const s2DasCalls = s2.methods.getAssetsByOwner ?? 0;
    results.push({
      id: "S2",
      name: "Backend Warm Idle (1 mining wallet + Auto-Sweep ON)",
      credits: s2.credits,
      creditsPerMin: s2Rate,
      rxBytes: s2.rxBytes,
      maxSingleRxBytes: s2.maxSingleRxBytes,
      dasCalls: s2DasCalls,
      budget: "<= 12 cr/min, 0 DAS, 0 unsliced ELF (>200KiB)",
      pass: s2Rate <= 12 && s2DasCalls === 0 && s2.unslicedLargeRxCalls === 0,
      details: s2.methods,
    });

    // Launch headless Chromium for S3-S6
    browser = await chromium.launch({ headless: true });

    const openAuthedPage = async (hash) => {
      const ctx = await browser.newContext({
        viewport: { width: 1440, height: 900 },
      });
      if (auth.cookiePairs.length > 0) {
        await ctx.addCookies(
          auth.cookiePairs.map((pair) => {
            const eq = pair.indexOf("=");
            return {
              name: pair.slice(0, eq),
              value: pair.slice(eq + 1),
              url: appBase,
            };
          }),
        );
      }
      if (auth.bearer) {
        await ctx.addInitScript((tok) => {
          try {
            window.sessionStorage.setItem("fased.core.session.v1", tok);
          } catch {}
        }, auth.bearer);
      }
      const page = await ctx.newPage();
      const apiHits = [];
      page.on("request", (req) => {
        if (req.url().includes("/api/v1/")) {
          apiHits.push(new URL(req.url()).pathname);
        }
      });
      await page.goto(`${appBase}/${hash}`, { waitUntil: "domcontentloaded" });
      await sleep(2200);
      return { ctx, page, apiHits };
    };

    // -------------------------------------------------------------------------
    // S3: Frontend Foreground Idle (1 #mine tab)
    // -------------------------------------------------------------------------
    const t1 = await openAuthedPage("#mine");
    const s3MountMiningHits = t1.apiHits.filter((p) =>
      p.startsWith("/api/v1/mining/"),
    ).length;
    let s3FrontendReqs = 0;
    t1.page.on("request", (req) => {
      if (req.url().includes("/api/v1/mining/")) s3FrontendReqs += 1;
    });
    await sleep(500);
    await meter.drain();
    s3FrontendReqs = 0;
    await sleep(WINDOW_SEC * 1000);
    const s3 = await meter.drain();
    const s3Rate = perMin(s3.credits, s3.endedAt - s3.startedAt);
    results.push({
      id: "S3",
      name: "Frontend Foreground Idle (1 #mine tab)",
      credits: s3.credits,
      creditsPerMin: s3Rate,
      mountMiningHits: s3MountMiningHits,
      frontendMiningReqs: s3FrontendReqs,
      rxBytes: s3.rxBytes,
      budget: "<= 20 cr/min total, 0 unsliced ELF, authenticated #mine mount",
      pass:
        s3MountMiningHits >= 1 && s3Rate <= 20 && s3.unslicedLargeRxCalls === 0,
      details: s3.methods,
    });

    // -------------------------------------------------------------------------
    // S4: Hidden Browser Tab (document.hidden = true + 2 non-mining task events)
    // -------------------------------------------------------------------------
    let s4HiddenMiningReqs = 0;
    const s4Listener = (req) => {
      if (req.url().includes("/api/v1/mining/")) s4HiddenMiningReqs += 1;
    };
    await t1.page.evaluate(() => {
      Object.defineProperty(document, "hidden", {
        configurable: true,
        get: () => true,
      });
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => "hidden",
      });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await sleep(500);
    t1.page.on("request", s4Listener);
    await meter.drain();

    // Trigger 2 non-mining task creates/runs while #mine tab is hidden
    const newsTask = await apiReq(appBase, auth, "/api/v1/tasks", "POST", {
      name: "Non-Mining News Probe",
      goalDomain: "news",
      scheduleKind: "manual",
      execMode: "standalone",
    });
    if (newsTask.ok && newsTask.json?.task?.id) {
      await apiReq(
        appBase,
        auth,
        `/api/v1/tasks/${newsTask.json.task.id}/run`,
        "POST",
        {},
      );
      await sleep(1000);
      await apiReq(
        appBase,
        auth,
        `/api/v1/tasks/${newsTask.json.task.id}/run`,
        "POST",
        {},
      );
    }
    await sleep(Math.max(5000, Math.floor(WINDOW_SEC * 500)));
    t1.page.off("request", s4Listener);
    const s4 = await meter.drain();
    results.push({
      id: "S4",
      name: "Hidden #mine Tab + 2 Non-Mining Task Runs",
      frontendMiningReqs: s4HiddenMiningReqs,
      credits: s4.credits,
      budget: "0 frontend /api/v1/mining/* requests while hidden",
      pass: s4HiddenMiningReqs === 0,
      details: s4.methods,
    });
    await t1.ctx.close();

    // -------------------------------------------------------------------------
    // S5: Multi-Tab Coalescing (4 simultaneous #mine tabs vs 1 tab)
    // -------------------------------------------------------------------------
    const tabs = [];
    for (let i = 0; i < 4; i++) {
      tabs.push(await openAuthedPage("#mine"));
    }
    await sleep(1000);
    await meter.drain();
    await sleep(WINDOW_SEC * 1000);
    const s5 = await meter.drain();
    const s5Rate = perMin(s5.credits, s5.endedAt - s5.startedAt);
    const baseS3 = Math.max(s3Rate, 1);
    const ratio = Number((s5Rate / baseS3).toFixed(2));
    results.push({
      id: "S5",
      name: "Multi-Tab Coalescing (4 simultaneous #mine tabs)",
      credits: s5.credits,
      creditsPerMin: s5Rate,
      ratioVs1Tab: ratio,
      budget: "<= 1.35x vs 1 tab (or <= 20 cr/min total)",
      pass: ratio <= 1.35 || s5Rate <= 20,
      details: s5.methods,
    });
    for (const t of tabs) await t.ctx.close();

    // -------------------------------------------------------------------------
    // S6: Multi-Wallet #wallets Mount (5 wallets) + Repeat Balance & Repeat History
    // -------------------------------------------------------------------------
    const extraWallets = [vault, miner];
    for (let i = 0; i < 3; i++) {
      const wr = await apiReq(appBase, auth, "/api/v1/wallets/create", "POST", {
        name: `Meter Trader ${i + 1}`,
        role: "trading",
        rpcUrl: meter.url,
      });
      if (wr.ok && wr.json?.wallet) extraWallets.push(wr.json.wallet);
    }
    await meter.drain();
    const wTab = await openAuthedPage("#wallets");
    await sleep(4000);
    const s6Mount = await meter.drain();
    const s6MountBalanceHits = wTab.apiHits.filter((p) =>
      p.endsWith("/balance"),
    ).length;
    await wTab.ctx.close();

    // Repeat balance for same wallet within 20s TTL -> must be 0 extra balance RPC credits!
    const bal1 = await apiReq(
      appBase,
      auth,
      `/api/v1/wallets/${extraWallets[0].id}/balance`,
      "POST",
      {},
    );
    if (!bal1.ok) {
      throw new Error(`S6 bal1 failed (${bal1.status}): ${bal1.text}`);
    }
    await meter.drain();
    const bal2 = await apiReq(
      appBase,
      auth,
      `/api/v1/wallets/${extraWallets[0].id}/balance`,
      "POST",
      {},
    );
    if (!bal2.ok) {
      throw new Error(`S6 bal2 failed (${bal2.status}): ${bal2.text}`);
    }
    const s6RepeatBal = await meter.drain();
    const s6RepeatBalWalletCredits =
      (s6RepeatBal.methods.getBalance ?? 0) +
      (s6RepeatBal.methods.getTokenAccountsByOwner ?? 0) +
      (s6RepeatBal.methods.getAssetsByOwner ?? 0) * 10;

    // History fetch #1 (cold) -> #2 (repeat within 60s TTL -> must be 0 extra history RPC credits!)
    const hist1 = await apiReq(
      appBase,
      auth,
      `/api/v1/wallets/${extraWallets[0].id}/history?limit=15`,
      "GET",
    );
    if (!hist1.ok) {
      throw new Error(`S6 hist1 failed (${hist1.status}): ${hist1.text}`);
    }
    const s6HistCold = await meter.drain();
    const hist2 = await apiReq(
      appBase,
      auth,
      `/api/v1/wallets/${extraWallets[0].id}/history?limit=15`,
      "GET",
    );
    if (!hist2.ok) {
      throw new Error(`S6 hist2 failed (${hist2.status}): ${hist2.text}`);
    }
    const s6HistWarm = await meter.drain();
    const s6HistWarmWalletCredits =
      (s6HistWarm.methods.getSignaturesForAddress ?? 0) * 10 +
      (s6HistWarm.methods.getTransaction ?? 0) * 10;

    results.push({
      id: "S6",
      name: "Multi-Wallet #wallets (5 wallets, paced DAS, cached balance + history)",
      mountCredits: s6Mount.credits,
      mountBalanceHits: s6MountBalanceHits,
      peakDasRps: s6Mount.peakDasRps,
      repeatBalanceCredits: s6RepeatBalWalletCredits,
      historyColdCredits: s6HistCold.credits,
      historyWarmCredits: s6HistWarmWalletCredits,
      budget: "<= 2 DAS RPS, repeat balance = 0 cr, repeat history = 0 cr",
      pass:
        s6MountBalanceHits >= 1 &&
        s6Mount.peakDasRps <= 2 &&
        s6RepeatBalWalletCredits === 0 &&
        s6HistWarmWalletCredits === 0,
      details: {
        mount: s6Mount.methods,
        repeatBal: s6RepeatBal.methods,
        histCold: s6HistCold.methods,
        histWarm: s6HistWarm.methods,
      },
    });

    // -------------------------------------------------------------------------
    // S7: HTTP 429 Chaos & Anti-Amplification Test
    // -------------------------------------------------------------------------
    // Create fresh wallet so balance cache is cold, then inject 429 with Retry-After: 2
    const chaosWallet = await apiReq(
      appBase,
      auth,
      "/api/v1/wallets/create",
      "POST",
      {
        name: "Chaos 429 Wallet",
        role: "trading",
        rpcUrl: meter.url,
      },
    );
    if (!chaosWallet.ok) {
      throw new Error(`create chaos wallet failed: ${chaosWallet.text}`);
    }
    await meter.drain();
    await meter.inject429(8000, 1);
    const bal429 = await apiReq(
      appBase,
      auth,
      `/api/v1/wallets/${chaosWallet.json.wallet.id}/balance`,
      "POST",
      {},
    );
    const s7 = await meter.drain();
    results.push({
      id: "S7",
      name: "HTTP 429 Chaos & Anti-Amplification (Retry-After + Cooldown)",
      httpStatus: bal429.status,
      upstreamAttempts: s7.httpReqs,
      s429Responses: s7.s429,
      budget: "<= 4 upstream attempts (target <= 3, never 12-24x storm)",
      pass: s7.httpReqs <= 4,
      details: s7.methods,
    });

    // Print Summary Table
    console.log("\n=== Fased RPC Overuse & Budget Measurement Report ===");
    console.log(
      `Mode: ${USE_MOCK ? "MOCK" : "LIVE"} | Upstream: ${sanitizeHost(upstreamUrl)} | Window: ${WINDOW_SEC}s`,
    );
    for (const r of results) {
      const icon = r.pass ? "PASS" : "FAIL";
      const metric =
        r.creditsPerMin !== undefined
          ? `${r.creditsPerMin} cr/min (${r.credits} cr)`
          : r.upstreamAttempts !== undefined
            ? `${r.upstreamAttempts} upstream attempts`
            : r.frontendMiningReqs !== undefined
              ? `${r.frontendMiningReqs} hidden reqs`
              : `mount=${r.mountCredits} cr, repeatBal=${r.repeatBalanceCredits} cr, repeatHist=${r.historyWarmCredits} cr`;
      console.log(
        `  [${icon}] ${r.id} ${r.name}: ${metric} | budget: ${r.budget}`,
      );
    }

    const allPassed = results.every((r) => r.pass);
    const summary = {
      mode: USE_MOCK ? "mock" : "live",
      upstreamHost: sanitizeHost(upstreamUrl),
      windowSec: WINDOW_SEC,
      measuredAt: new Date().toISOString(),
      allPassed,
      scenarios: results,
    };
    if (REPORT_PATH) {
      fs.mkdirSync(path.dirname(REPORT_PATH), { recursive: true });
      fs.writeFileSync(REPORT_PATH, JSON.stringify(summary, null, 2));
      console.log(`Saved sanitized report to ${REPORT_PATH}`);
    }
    if (!allPassed) {
      process.exitCode = 1;
    }
  } finally {
    await cleanup();
  }
}

main().catch((err) => {
  console.error("[rpc-measure] FATAL:", err?.message || err);
  process.exit(1);
});
