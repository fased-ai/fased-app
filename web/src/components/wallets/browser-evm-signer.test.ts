import { afterEach, describe, expect, it, vi } from "vitest";
import {
  discoverBrowserEvmProviders,
  extractWalletErrorMessage,
  findConnectedBrowserEvmProvider,
  NoBrowserWalletError,
  pickBrowserEvmProvider,
  sendArbitrumTxWithBrowserWallet,
  signEip712WithBrowserWallet,
  signPersonalMessageWithBrowserWallet,
  type BrowserEthereumProvider,
} from "./browser-evm-signer";

const SAMPLE_SIG = "0x" + "11".repeat(32) + "22".repeat(32) + "1b";

const SAMPLE_TYPED_DATA = {
  domain: {
    name: "HyperliquidSignTransaction",
    version: "1",
    chainId: 421614,
    verifyingContract: "0x0000000000000000000000000000000000000000",
  },
  primaryType: "HyperliquidTransaction:ApproveAgent",
  types: {},
  message: { agentName: "Hyperliquid Test" },
};

afterEach(() => {
  vi.restoreAllMocks();
  delete (globalThis as unknown as { window?: unknown }).window;
});

function installMockWindow(ethereum?: unknown): EventTarget {
  const et = new EventTarget();
  const win = {
    ethereum,
    addEventListener: et.addEventListener.bind(et),
    removeEventListener: et.removeEventListener.bind(et),
    dispatchEvent: et.dispatchEvent.bind(et),
  };
  (globalThis as unknown as { window?: unknown }).window = win;
  return et;
}

describe("browser-evm-signer", () => {
  it("extracts readable errors from plain EIP-1193 RPC error objects", () => {
    expect(
      extractWalletErrorMessage(
        { code: 4001, message: "User rejected the request." },
        "fallback",
      ),
    ).toBe("Signature cancelled in wallet");
    expect(
      extractWalletErrorMessage(
        { code: -32002, message: "Request already pending." },
        "fallback",
      ),
    ).toContain("already open");
    expect(
      extractWalletErrorMessage(
        {
          code: 4100,
          message:
            "The requested account and/or method has not been authorized by the user.",
        },
        "fallback",
      ),
    ).toContain("not been authorized");
  });

  it("throws NoBrowserWalletError when no EIP-6963 or window.ethereum provider exists", async () => {
    await expect(
      signEip712WithBrowserWallet({
        expectedAddress: "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
        network: "testnet",
        typedData: SAMPLE_TYPED_DATA,
      }),
    ).rejects.toBeInstanceOf(NoBrowserWalletError);
  });

  it("requires a choice before contacting either extension, even for a known address", async () => {
    const phantom: BrowserEthereumProvider = {
      isPhantom: true,
      request: vi.fn(async ({ method }) => {
        if (method === "eth_accounts") return [];
        return null;
      }),
    };
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        if (method === "eth_accounts") {
          return ["0xe963c638959e8d15269ed65ac101da08b536fafa"];
        }
        return null;
      }),
    };
    const win = installMockWindow(phantom);

    const listener = () => {
      win.dispatchEvent(
        new CustomEvent("eip6963:announceProvider", {
          detail: {
            info: { name: "Phantom", rdns: "app.phantom" },
            provider: phantom,
          },
        }),
      );
      win.dispatchEvent(
        new CustomEvent("eip6963:announceProvider", {
          detail: {
            info: { name: "MetaMask", rdns: "io.metamask" },
            provider: metamask,
          },
        }),
      );
    };
    win.addEventListener("eip6963:requestProvider", listener);
    try {
      await expect(
        pickBrowserEvmProvider("0xE963c638959E8d15269ED65Ac101da08b536Fafa"),
      ).rejects.toThrow(/choose/i);
      expect(phantom.request).not.toHaveBeenCalled();
      expect(metamask.request).not.toHaveBeenCalled();
    } finally {
      win.removeEventListener("eip6963:requestProvider", listener);
    }
  });

  it("self-heals MetaMask Issue #47773 (4100 after wallet_addEthereumChain) via revoke + re-request", async () => {
    let chainHex = "0x1";
    let signAttempts = 0;
    const calls: string[] = [];
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        calls.push(method);
        switch (method) {
          case "eth_requestAccounts":
            return ["0xe963c638959e8d15269ed65ac101da08b536fafa"];
          case "eth_chainId":
            return chainHex;
          case "wallet_switchEthereumChain":
            if (chainHex !== "0x66eee") {
              throw { code: 4902, message: 'Unrecognized chain ID "0x66eee".' };
            }
            return null;
          case "wallet_addEthereumChain":
            chainHex = "0x66eee";
            return null;
          case "wallet_revokePermissions":
            return null;
          case "eth_signTypedData_v4":
            signAttempts++;
            if (signAttempts === 1) {
              throw {
                code: 4100,
                message:
                  "The requested account and/or method has not been authorized by the user.",
              };
            }
            return SAMPLE_SIG;
          default:
            return null;
        }
      }),
    };
    installMockWindow(metamask);

    const res = await signEip712WithBrowserWallet({
      expectedAddress: "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
      network: "testnet",
      typedData: SAMPLE_TYPED_DATA,
    });
    expect(res.r).toBe("0x" + "11".repeat(32));
    expect(res.s).toBe("0x" + "22".repeat(32));
    expect(res.v).toBe(27);
    expect(signAttempts).toBe(2);
    expect(calls).toContain("wallet_addEthereumChain");
    expect(calls).toContain("wallet_revokePermissions");
  });

  it("rejects clearly when connected browser wallet does not match expected Main address", async () => {
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        if (method === "eth_requestAccounts") {
          return ["0x1111111111111111111111111111111111111111"];
        }
        return "0x66eee";
      }),
    };
    installMockWindow(metamask);

    await expect(
      signEip712WithBrowserWallet({
        expectedAddress: "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
        network: "testnet",
        typedData: SAMPLE_TYPED_DATA,
      }),
    ).rejects.toThrow(/MetaMask is connected to 0x1111…1111, not 0xE963…Fafa/);
  });

  it("matches secondary MetaMask account authorized in wallet_getPermissions caveats without re-prompting", async () => {
    const calls: string[] = [];
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        calls.push(method);
        if (method === "eth_accounts") {
          return ["0xe963c638959e8d15269ed65ac101da08b536fafa"];
        }
        if (method === "wallet_getPermissions") {
          return [
            {
              parentCapability: "eth_accounts",
              caveats: [
                {
                  type: "restrictReturnedAccounts",
                  value: [
                    "0xe963c638959e8d15269ed65ac101da08b536fafa",
                    "0x226bce46f56aa7ad74399555e987ec9b03057bf1",
                  ],
                },
              ],
            },
          ];
        }
        if (method === "personal_sign") return "0xabc999";
        return null;
      }),
    };
    installMockWindow(metamask);

    const res = await signPersonalMessageWithBrowserWallet({
      expectedAddress: "0x226Bce46f56aA7Ad74399555e987EC9b03057bF1",
      message: "register lighter api key",
      provider: metamask,
      providerName: "MetaMask",
    });
    expect(res.signerAddr.toLowerCase()).toBe(
      "0x226bce46f56aa7ad74399555e987ec9b03057bf1",
    );
    expect(res.signature).toBe("0xabc999");
    expect(calls).not.toContain("wallet_requestPermissions");
    expect(calls).not.toContain("wallet_revokePermissions");
  });

  it("falls back to wallet_revokePermissions when wallet_requestPermissions silently auto-resolves with mismatched account", async () => {
    let selected = "0xe963c638959e8d15269ed65ac101da08b536fafa";
    const calls: string[] = [];
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        calls.push(method);
        if (method === "eth_accounts" || method === "eth_requestAccounts") {
          return [selected];
        }
        if (method === "wallet_getPermissions") return [];
        if (method === "wallet_requestPermissions") {
          return [{ parentCapability: "eth_accounts", caveats: [] }];
        }
        if (method === "wallet_revokePermissions") {
          selected = "0x226bce46f56aa7ad74399555e987ec9b03057bf1";
          return null;
        }
        if (method === "personal_sign") return "0xfeed77";
        return null;
      }),
    };
    installMockWindow(metamask);

    const res = await signPersonalMessageWithBrowserWallet({
      expectedAddress: "0x226Bce46f56aA7Ad74399555e987EC9b03057bF1",
      message: "register lighter api key",
      provider: metamask,
      providerName: "MetaMask",
    });
    expect(calls).toContain("wallet_requestPermissions");
    expect(calls).toContain("wallet_revokePermissions");
    expect(res.signerAddr.toLowerCase()).toBe(
      "0x226bce46f56aa7ad74399555e987ec9b03057bf1",
    );
    expect(res.signature).toBe("0xfeed77");
  });

  it("prompts wallet_requestPermissions on account mismatch so user can pick expectedAddress in one step", async () => {
    let selected = "0xe963c638959e8d15269ed65ac101da08b536fafa";
    const calls: string[] = [];
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        calls.push(method);
        if (method === "eth_requestAccounts") return [selected];
        if (method === "wallet_requestPermissions") {
          selected = "0x226bce46f56aa7ad74399555e987ec9b03057bf1";
          return [{ parentCapability: "eth_accounts" }];
        }
        if (method === "personal_sign") return "0xbeef01";
        return null;
      }),
    };
    installMockWindow(metamask);

    const res = await signPersonalMessageWithBrowserWallet({
      expectedAddress: "0x226Bce46f56aA7Ad74399555e987EC9b03057bF1",
      message: "register lighter api key",
    });
    expect(calls).toContain("wallet_requestPermissions");
    expect(res.signerAddr.toLowerCase()).toBe(
      "0x226bce46f56aa7ad74399555e987ec9b03057bf1",
    );
    expect(res.signature).toBe("0xbeef01");
  });

  it("supports personal_sign and Arbitrum tx signing with 4100 recovery", async () => {
    let personalAttempts = 0;
    let txAttempts = 0;
    const provider: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        if (method === "eth_requestAccounts") {
          return ["0xe963c638959e8d15269ed65ac101da08b536fafa"];
        }
        if (method === "eth_chainId") return "0xa4b1";
        if (method === "wallet_revokePermissions") return null;
        if (method === "personal_sign") {
          personalAttempts++;
          if (personalAttempts === 1) throw { code: 4100, message: "unauth" };
          return "0xdeadbeef";
        }
        if (method === "eth_sendTransaction") {
          txAttempts++;
          if (txAttempts === 1) throw { code: 4100, message: "unauth" };
          return "0xabc123";
        }
        return null;
      }),
    };
    installMockWindow(provider);

    const pRes = await signPersonalMessageWithBrowserWallet({
      expectedAddress: "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
      message: "lighter auth",
    });
    expect(pRes.signature).toBe("0xdeadbeef");
    expect(personalAttempts).toBe(2);

    const txRes = await sendArbitrumTxWithBrowserWallet({
      expectedAddress: "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
      network: "mainnet",
      to: "0xaf88d065e77c8cc2239327c5edb3a432268e5831",
      data: "0xa9059cbb",
    });
    expect(txRes.txHash).toBe("0xabc123");
    expect(txAttempts).toBe(2);
  });

  it("skips spoofed legacy window.ethereum when EIP-6963 providers are announced and supports explicit provider selection", async () => {
    const spoofedWindowEth: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async () => {
        throw new Error("spoofed window.ethereum should not be called");
      }),
    };
    const phantom: BrowserEthereumProvider = {
      isPhantom: true,
      request: vi.fn(async ({ method }) => {
        if (method === "eth_accounts") return [];
        if (method === "eth_requestAccounts") {
          return ["0xE963c638959E8d15269ED65Ac101da08b536Fafa"];
        }
        if (method === "eth_chainId") return "0x66eee";
        if (method === "eth_signTypedData_v4") return SAMPLE_SIG;
        return null;
      }),
    };
    const metamask: BrowserEthereumProvider = {
      isMetaMask: true,
      request: vi.fn(async ({ method }) => {
        if (method === "eth_accounts") return [];
        return null;
      }),
    };
    const win = installMockWindow(spoofedWindowEth);
    const listener = () => {
      win.dispatchEvent(
        new CustomEvent("eip6963:announceProvider", {
          detail: {
            info: {
              name: "Phantom",
              rdns: "app.phantom",
              icon: "data:image/svg+xml;base64,PHN2Zy8+",
            },
            provider: phantom,
          },
        }),
      );
      win.dispatchEvent(
        new CustomEvent("eip6963:announceProvider", {
          detail: {
            info: {
              name: "MetaMask",
              rdns: "io.metamask",
              icon: "data:image/svg+xml;base64,PHN2Zy8+",
            },
            provider: metamask,
          },
        }),
      );
    };
    win.addEventListener("eip6963:requestProvider", listener);
    try {
      const providers = await discoverBrowserEvmProviders(10);
      expect(providers.map((p) => p.rdns)).toEqual([
        "io.metamask",
        "app.phantom",
      ]);
      expect(providers[0].icon).toContain("data:image/svg+xml");
      expect(
        await findConnectedBrowserEvmProvider(
          providers,
          "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
        ),
      ).toBeNull();

      const res = await signEip712WithBrowserWallet({
        expectedAddress: "0xE963c638959E8d15269ED65Ac101da08b536Fafa",
        network: "testnet",
        typedData: SAMPLE_TYPED_DATA,
        provider: phantom,
      });
      expect(res.v).toBe(27);
      expect(spoofedWindowEth.request).not.toHaveBeenCalled();
    } finally {
      win.removeEventListener("eip6963:requestProvider", listener);
    }
  });
});
