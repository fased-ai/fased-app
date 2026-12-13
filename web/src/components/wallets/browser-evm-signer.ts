export interface BrowserEthereumProvider {
  request: (args: { method: string; params?: unknown[] }) => Promise<unknown>;
  isMetaMask?: boolean;
  isRabby?: boolean;
  isPhantom?: boolean;
  isCoinbaseWallet?: boolean;
  providers?: BrowserEthereumProvider[];
}

export interface DiscoveredEvmProvider {
  name: string;
  rdns: string;
  icon?: string;
  provider: BrowserEthereumProvider;
}

interface Eip6963AnnounceDetail {
  info?: {
    uuid?: string;
    name?: string;
    icon?: string;
    rdns?: string;
  };
  provider?: BrowserEthereumProvider;
}

export class NoBrowserWalletError extends Error {
  readonly code = "no_browser_wallet";
  constructor(message = "No browser EVM wallet detected") {
    super(message);
    this.name = "NoBrowserWalletError";
  }
}

export function extractWalletErrorCode(err: unknown): number {
  if (!err || typeof err !== "object") return 0;
  const obj = err as {
    code?: unknown;
    cause?: { code?: unknown };
    error?: { code?: unknown };
    data?: { originalError?: { code?: unknown } };
  };
  for (const candidate of [
    obj.code,
    obj.cause?.code,
    obj.error?.code,
    obj.data?.originalError?.code,
  ]) {
    const num = Number(candidate);
    if (Number.isFinite(num) && num !== 0) return num;
  }
  return 0;
}

export function extractWalletErrorMessage(
  err: unknown,
  fallback: string,
): string {
  const code = extractWalletErrorCode(err);
  if (code === 4001) {
    return "Signature cancelled in wallet";
  }
  if (code === -32002) {
    return "Wallet prompt is already open — check your browser extension";
  }
  if (err instanceof Error && err.message.trim()) {
    return err.message.trim();
  }
  if (err && typeof err === "object") {
    const obj = err as {
      message?: unknown;
      shortMessage?: unknown;
      data?: { message?: unknown };
      cause?: { message?: unknown };
      error?: { message?: unknown };
    };
    for (const candidate of [
      obj.shortMessage,
      obj.message,
      obj.data?.message,
      obj.cause?.message,
      obj.error?.message,
    ]) {
      if (typeof candidate === "string" && candidate.trim()) {
        if (code === 4100) {
          return `${candidate.trim()} (reconnect this site in your browser wallet and retry)`;
        }
        return candidate.trim();
      }
    }
  }
  if (code === 4100) {
    return "Wallet permission rejected (4100). Reconnect this site in your browser wallet and retry.";
  }
  return fallback;
}

function shortAddr(addr: string): string {
  const trimmed = addr.trim();
  if (trimmed.length <= 12) return trimmed;
  return `${trimmed.slice(0, 6)}…${trimmed.slice(-4)}`;
}

function providerLabel(p: BrowserEthereumProvider): {
  name: string;
  rdns: string;
} {
  if (p.isRabby) return { name: "Rabby", rdns: "io.rabby" };
  if (p.isMetaMask && !p.isPhantom) {
    return { name: "MetaMask", rdns: "io.metamask" };
  }
  if (p.isCoinbaseWallet) {
    return { name: "Coinbase Wallet", rdns: "com.coinbase.wallet" };
  }
  if (p.isPhantom) return { name: "Phantom", rdns: "app.phantom" };
  return { name: "Browser Wallet", rdns: "injected" };
}

function providerPriority(rdns: string, p: BrowserEthereumProvider): number {
  const lower = rdns.toLowerCase();
  if (lower === "io.metamask" || (p.isMetaMask && !p.isPhantom && !p.isRabby)) {
    return 100;
  }
  if (lower === "io.rabby" || p.isRabby) return 95;
  if (lower === "com.coinbase.wallet" || p.isCoinbaseWallet) return 85;
  if (lower === "app.phantom" || p.isPhantom) return 60;
  if (lower && lower !== "injected") return 75;
  return 50;
}

export async function discoverBrowserEvmProviders(
  timeoutMs = 60,
): Promise<DiscoveredEvmProvider[]> {
  if (typeof window === "undefined") return [];
  const seen = new Set<BrowserEthereumProvider>();
  const seenRdns = new Set<string>();
  const list: DiscoveredEvmProvider[] = [];

  const pushProvider = (
    provider: BrowserEthereumProvider | undefined,
    name?: string,
    rdns?: string,
    icon?: string,
  ) => {
    if (!provider || typeof provider.request !== "function") return;
    if (seen.has(provider)) return;
    const inferred = providerLabel(provider);
    const cleanRdns = (rdns || inferred.rdns).trim() || "injected";
    const normRdns = cleanRdns.toLowerCase();
    if (normRdns !== "injected" && seenRdns.has(normRdns)) return;
    seen.add(provider);
    if (normRdns !== "injected") seenRdns.add(normRdns);
    list.push({
      name: (name || inferred.name).trim() || "Browser Wallet",
      rdns: cleanRdns,
      icon: typeof icon === "string" && icon.trim() ? icon.trim() : undefined,
      provider,
    });
  };

  let eip6963Found = 0;
  if (
    typeof window.addEventListener === "function" &&
    typeof window.dispatchEvent === "function"
  ) {
    const onAnnounce = (ev: Event) => {
      const detail = (ev as CustomEvent<Eip6963AnnounceDetail>).detail;
      if (detail?.provider) {
        const before = list.length;
        pushProvider(
          detail.provider,
          detail.info?.name,
          detail.info?.rdns,
          detail.info?.icon,
        );
        if (list.length > before) eip6963Found++;
      }
    };
    window.addEventListener("eip6963:announceProvider", onAnnounce);
    try {
      window.dispatchEvent(new Event("eip6963:requestProvider"));
      if (timeoutMs > 0) {
        await new Promise((r) => setTimeout(r, timeoutMs));
      }
    } finally {
      window.removeEventListener("eip6963:announceProvider", onAnnounce);
    }
  }

  // Only fall back to legacy window.ethereum when EIP-6963 announced no providers.
  // When EIP-6963 is active (MetaMask + Phantom + Rabby), window.ethereum is often a
  // spoofing proxy (e.g. Phantom's evmAsk.js reporting isMetaMask=true) that hijacks prompts.
  if (eip6963Found === 0) {
    const injected = (
      window as unknown as { ethereum?: BrowserEthereumProvider }
    ).ethereum;
    if (injected) {
      if (Array.isArray(injected.providers)) {
        for (const sub of injected.providers) {
          pushProvider(sub);
        }
      }
      pushProvider(injected);
    }
  }

  list.sort(
    (a, b) =>
      providerPriority(b.rdns, b.provider) -
      providerPriority(a.rdns, a.provider),
  );
  return list;
}

function mergeUniqueAddresses(...lists: string[][]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const list of lists) {
    for (const raw of list) {
      const clean = typeof raw === "string" ? raw.trim() : "";
      if (!clean) continue;
      const lower = clean.toLowerCase();
      if (seen.has(lower)) continue;
      seen.add(lower);
      out.push(clean);
    }
  }
  return out;
}

function extractPermittedAccounts(perms: unknown): string[] {
  if (!Array.isArray(perms)) return [];
  const out: string[] = [];
  for (const item of perms) {
    if (!item || typeof item !== "object") continue;
    const perm = item as {
      parentCapability?: unknown;
      caveats?: Array<{ type?: unknown; value?: unknown }>;
    };
    if (perm.parentCapability !== "eth_accounts") continue;
    if (!Array.isArray(perm.caveats)) continue;
    for (const cav of perm.caveats) {
      if (
        cav &&
        cav.type === "restrictReturnedAccounts" &&
        Array.isArray(cav.value)
      ) {
        for (const addr of cav.value) {
          if (typeof addr === "string" && addr.trim().length > 0) {
            out.push(addr.trim());
          }
        }
      }
    }
  }
  return mergeUniqueAddresses(out);
}

export async function probeBrowserEvmProviders(
  providers: DiscoveredEvmProvider[],
): Promise<Array<{ entry: DiscoveredEvmProvider; accounts: string[] }>> {
  return await Promise.all(
    providers.map(async (entry) => ({
      entry,
      accounts: await readAccountsQuietly(entry.provider),
    })),
  );
}

export async function findConnectedBrowserEvmProvider(
  providers: DiscoveredEvmProvider[],
  expectedAddress?: string,
): Promise<DiscoveredEvmProvider | null> {
  const want = (expectedAddress || "").trim().toLowerCase();
  if (!want || providers.length === 0) return null;
  const probed = await probeBrowserEvmProviders(providers);
  const exactMatch = probed.find((item) =>
    item.accounts.some((addr) => addr.trim().toLowerCase() === want),
  );
  return exactMatch ? exactMatch.entry : null;
}

async function readAccountsQuietly(
  provider: BrowserEthereumProvider,
  timeoutMs = 350,
): Promise<string[]> {
  const readOne = async (method: string): Promise<unknown> => {
    try {
      return await Promise.race([
        provider.request({ method }),
        new Promise<unknown>((resolve) =>
          setTimeout(() => resolve([]), timeoutMs),
        ),
      ]);
    } catch {
      return [];
    }
  };
  const [rawAccts, rawPerms] = await Promise.all([
    readOne("eth_accounts"),
    readOne("wallet_getPermissions"),
  ]);
  const direct = Array.isArray(rawAccts)
    ? rawAccts.filter(
        (x): x is string => typeof x === "string" && x.trim().length > 0,
      )
    : [];
  const permitted = extractPermittedAccounts(rawPerms);
  return mergeUniqueAddresses(direct, permitted);
}

export async function pickBrowserEvmProvider(
  expectedAddress?: string,
): Promise<DiscoveredEvmProvider | null> {
  const providers = await discoverBrowserEvmProviders();
  if (providers.length === 0) return null;
  if (providers.length === 1) return providers[0];

  const want = (expectedAddress || "").trim().toLowerCase();
  if (want) {
    const probed = await Promise.all(
      providers.map(async (entry) => ({
        entry,
        accounts: await readAccountsQuietly(entry.provider),
      })),
    );
    const exactMatch = probed.find((item) =>
      item.accounts.some((addr) => addr.trim().toLowerCase() === want),
    );
    if (exactMatch) return exactMatch.entry;

    const anyConnected = probed.find((item) => item.accounts.length > 0);
    if (anyConnected) return anyConnected.entry;
  }

  return providers[0];
}

export function splitEip712Signature(sigHex: string): {
  r: string;
  s: string;
  v: number;
} {
  const clean = sigHex.trim().replace(/^0x/i, "");
  if (clean.length < 130 || !/^[0-9a-fA-F]+$/.test(clean)) {
    throw new Error("Unexpected EIP-712 signature format from browser wallet");
  }
  const r = `0x${clean.slice(0, 64)}`;
  const s = `0x${clean.slice(64, 128)}`;
  let v = Number.parseInt(clean.slice(128, 130), 16);
  if (v < 27) v += 27;
  return { r, s, v };
}

function arbitrumChainParams(isTestnet: boolean) {
  return isTestnet
    ? {
        chainId: "0x66eee",
        chainName: "Arbitrum Sepolia",
        nativeCurrency: { name: "ETH", symbol: "ETH", decimals: 18 },
        rpcUrls: ["https://sepolia-rollup.arbitrum.io/rpc"],
        blockExplorerUrls: ["https://sepolia.arbiscan.io"],
      }
    : {
        chainId: "0xa4b1",
        chainName: "Arbitrum One",
        nativeCurrency: { name: "ETH", symbol: "ETH", decimals: 18 },
        rpcUrls: ["https://arb1.arbitrum.io/rpc"],
        blockExplorerUrls: ["https://arbiscan.io"],
      };
}

function isUnrecognizedChainError(err: unknown): boolean {
  const code = extractWalletErrorCode(err);
  if (code === 4902) return true;
  const msg = extractWalletErrorMessage(err, "").toLowerCase();
  return (
    msg.includes("unrecognized chain") ||
    msg.includes("try adding the chain") ||
    msg.includes("wallet_addethereumchain")
  );
}

async function readChainIdHex(
  provider: BrowserEthereumProvider,
): Promise<string> {
  try {
    const raw = await provider.request({ method: "eth_chainId" });
    return typeof raw === "string" ? raw.trim().toLowerCase() : "";
  } catch {
    return "";
  }
}

export async function ensureArbitrumChain(
  provider: BrowserEthereumProvider,
  network?: string,
): Promise<{ chainHex: string; added: boolean }> {
  const isTestnet = (network || "").toLowerCase() === "testnet";
  const wantChainHex = isTestnet ? "0x66eee" : "0xa4b1";
  const current = await readChainIdHex(provider);
  if (current === wantChainHex) {
    return { chainHex: wantChainHex, added: false };
  }

  let added = false;
  try {
    await provider.request({
      method: "wallet_switchEthereumChain",
      params: [{ chainId: wantChainHex }],
    });
  } catch (switchErr) {
    const code = extractWalletErrorCode(switchErr);
    if (code === 4001) {
      throw switchErr;
    }
    if (isUnrecognizedChainError(switchErr)) {
      await provider.request({
        method: "wallet_addEthereumChain",
        params: [arbitrumChainParams(isTestnet)],
      });
      added = true;
      // Give MetaMask/extension a brief tick to finish switching to the newly-added chain.
      for (let i = 0; i < 6; i++) {
        if ((await readChainIdHex(provider)) === wantChainHex) break;
        await new Promise((r) => setTimeout(r, 120));
      }
      if ((await readChainIdHex(provider)) !== wantChainHex) {
        try {
          await provider.request({
            method: "wallet_switchEthereumChain",
            params: [{ chainId: wantChainHex }],
          });
        } catch {
          // Best-effort follow-up switch; downstream signing will report clearly if still mismatched.
        }
      }
    }
  }
  return { chainHex: wantChainHex, added };
}

async function resolveSignerAddress(
  provider: BrowserEthereumProvider,
  expectedAddress?: string,
  providerName?: string,
): Promise<string> {
  const walletLabel =
    (providerName || "").trim() || providerLabel(provider).name;
  const readRequested = async (): Promise<string[]> => {
    const raw = (await provider.request({
      method: "eth_requestAccounts",
    })) as string[];
    const direct = Array.isArray(raw)
      ? raw.filter(
          (x): x is string => typeof x === "string" && x.trim().length > 0,
        )
      : [];
    const quiet = await readAccountsQuietly(provider, 250);
    return mergeUniqueAddresses(direct, quiet);
  };
  const want = (expectedAddress || "").trim().toLowerCase();
  if (want) {
    // Check already-permitted accounts first (including multi-account MetaMask
    // wallet_getPermissions caveats) so switching between Hyperliquid and Lighter
    // accounts inside the same wallet works with zero re-prompting.
    const alreadyAuthorized = await readAccountsQuietly(provider, 350);
    const alreadyMatched = alreadyAuthorized.find(
      (a) => a.trim().toLowerCase() === want,
    );
    if (alreadyMatched) return alreadyMatched;
  }

  let accounts = await readRequested();
  if (want) {
    const matched = accounts.find((a) => a.trim().toLowerCase() === want);
    if (matched) return matched;
    // When the site was previously connected to a different account (e.g. Account 1
    // for Hyperliquid while Lighter uses Account 2), eth_requestAccounts silently
    // returns only the previously-permitted account. Trigger wallet_requestPermissions
    // so MetaMask/Rabby opens its multi-account selector directly.
    let permPrompted = false;
    try {
      const startedAt = Date.now();
      const permRes = await provider.request({
        method: "wallet_requestPermissions",
        params: [{ eth_accounts: {} }],
      });
      permPrompted = Date.now() - startedAt >= 250;
      const fromPerm = extractPermittedAccounts(permRes);
      const afterPerm = mergeUniqueAddresses(fromPerm, await readRequested());
      accounts = afterPerm;
      const matchedAfterPerm = afterPerm.find(
        (a) => a.trim().toLowerCase() === want,
      );
      if (matchedAfterPerm) return matchedAfterPerm;
    } catch (permErr) {
      if (extractWalletErrorCode(permErr) === 4001) {
        throw permErr;
      }
      // Wallet may not implement wallet_requestPermissions; try revoke fallback below.
    }

    // If wallet_requestPermissions was unsupported or auto-resolved silently without
    // showing an account picker, revoke eth_accounts permission and re-request so the
    // wallet extension opens its full account checklist.
    if (!permPrompted) {
      try {
        await provider.request({
          method: "wallet_revokePermissions",
          params: [{ eth_accounts: {} }],
        });
        await new Promise((r) => setTimeout(r, 120));
        accounts = await readRequested();
        const matchedAfterRevoke = accounts.find(
          (a) => a.trim().toLowerCase() === want,
        );
        if (matchedAfterRevoke) return matchedAfterRevoke;
      } catch (revokeErr) {
        if (extractWalletErrorCode(revokeErr) === 4001) {
          throw revokeErr;
        }
      }
    }

    if (accounts.length > 0) {
      throw new Error(
        `${walletLabel} is connected to ${shortAddr(accounts[0])}, not ${shortAddr(expectedAddress || "")}. In ${walletLabel}, connect/check ${shortAddr(expectedAddress || "")} for this site (you can check multiple accounts to use both Hyperliquid and Lighter at once), then retry.`,
      );
    }
    throw new Error("No account connected in browser wallet");
  }
  if (accounts.length > 0) return accounts[0];
  throw new Error("No account connected in browser wallet");
}

/**
 * Self-heals MetaMask's CAIP-2 multichain scope bug (Issue #47773), where adding
 * a new network via wallet_addEthereumChain leaves eip155:<chainId> with an empty
 * permitted accounts list and causes eth_signTypedData_v4 / eth_sendTransaction
 * to fail with EIP-1193 code 4100 even though eth_accounts looks connected.
 *
 * Revoking eth_accounts and re-requesting while already on the target chain
 * binds the active account to every permitted chain scope cleanly.
 */
async function reauthorizeAccountForActiveChain(
  provider: BrowserEthereumProvider,
  network: string | undefined,
  expectedAddress: string | undefined,
  providerName?: string,
): Promise<string> {
  try {
    await provider.request({
      method: "wallet_revokePermissions",
      params: [{ eth_accounts: {} }],
    });
    await new Promise((r) => setTimeout(r, 120));
  } catch {
    // Older wallets may not support wallet_revokePermissions; try wallet_requestPermissions next.
    try {
      await provider.request({
        method: "wallet_requestPermissions",
        params: [{ eth_accounts: {} }],
      });
    } catch (permErr) {
      if (extractWalletErrorCode(permErr) === 4001) {
        throw permErr;
      }
    }
  }
  const signerAddr = await resolveSignerAddress(
    provider,
    expectedAddress,
    providerName,
  );
  if (network) {
    await ensureArbitrumChain(provider, network);
  }
  return signerAddr;
}

export async function signEip712WithBrowserWallet(opts: {
  expectedAddress?: string;
  network?: string;
  typedData: Record<string, unknown>;
  provider?: BrowserEthereumProvider;
  providerName?: string;
}): Promise<{ r: string; s: string; v: number; signerAddr: string }> {
  const picked = opts.provider
    ? null
    : await pickBrowserEvmProvider(opts.expectedAddress);
  const provider = opts.provider ?? picked?.provider;
  const providerName = opts.providerName ?? picked?.name;
  if (!provider) {
    throw new NoBrowserWalletError();
  }
  let signerAddr = await resolveSignerAddress(
    provider,
    opts.expectedAddress,
    providerName,
  );
  await ensureArbitrumChain(provider, opts.network);
  const serialized = JSON.stringify(opts.typedData);

  let sigHex: string;
  try {
    sigHex = (await provider.request({
      method: "eth_signTypedData_v4",
      params: [signerAddr, serialized],
    })) as string;
  } catch (err) {
    if (extractWalletErrorCode(err) !== 4100) {
      throw err;
    }
    signerAddr = await reauthorizeAccountForActiveChain(
      provider,
      opts.network,
      opts.expectedAddress,
      providerName,
    );
    sigHex = (await provider.request({
      method: "eth_signTypedData_v4",
      params: [signerAddr, serialized],
    })) as string;
  }
  const { r, s, v } = splitEip712Signature(sigHex);
  return { r, s, v, signerAddr };
}

export async function sendArbitrumTxWithBrowserWallet(opts: {
  expectedAddress?: string;
  network?: string;
  to: string;
  data: string;
  value?: string;
  provider?: BrowserEthereumProvider;
  providerName?: string;
}): Promise<{ txHash: string; signerAddr: string }> {
  const picked = opts.provider
    ? null
    : await pickBrowserEvmProvider(opts.expectedAddress);
  const provider = opts.provider ?? picked?.provider;
  const providerName = opts.providerName ?? picked?.name;
  if (!provider) {
    throw new NoBrowserWalletError();
  }
  let signerAddr = await resolveSignerAddress(
    provider,
    opts.expectedAddress,
    providerName,
  );
  await ensureArbitrumChain(provider, opts.network);

  const sendOnce = (from: string) =>
    provider.request({
      method: "eth_sendTransaction",
      params: [
        {
          from,
          to: opts.to,
          data: opts.data,
          value: opts.value ?? "0x0",
        },
      ],
    }) as Promise<string>;

  let txHash: string;
  try {
    txHash = await sendOnce(signerAddr);
  } catch (err) {
    if (extractWalletErrorCode(err) !== 4100) {
      throw err;
    }
    signerAddr = await reauthorizeAccountForActiveChain(
      provider,
      opts.network,
      opts.expectedAddress,
      providerName,
    );
    txHash = await sendOnce(signerAddr);
  }
  return { txHash, signerAddr };
}

export async function signPersonalMessageWithBrowserWallet(opts: {
  expectedAddress?: string;
  message: string;
  provider?: BrowserEthereumProvider;
  providerName?: string;
}): Promise<{ signature: string; signerAddr: string }> {
  const picked = opts.provider
    ? null
    : await pickBrowserEvmProvider(opts.expectedAddress);
  const provider = opts.provider ?? picked?.provider;
  const providerName = opts.providerName ?? picked?.name;
  if (!provider) {
    throw new NoBrowserWalletError();
  }
  let signerAddr = await resolveSignerAddress(
    provider,
    opts.expectedAddress,
    providerName,
  );

  let signature: string;
  try {
    signature = (await provider.request({
      method: "personal_sign",
      params: [opts.message, signerAddr],
    })) as string;
  } catch (err) {
    if (extractWalletErrorCode(err) !== 4100) {
      throw err;
    }
    signerAddr = await reauthorizeAccountForActiveChain(
      provider,
      undefined,
      opts.expectedAddress,
      providerName,
    );
    signature = (await provider.request({
      method: "personal_sign",
      params: [opts.message, signerAddr],
    })) as string;
  }
  return { signature, signerAddr };
}
