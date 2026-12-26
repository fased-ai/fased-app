import { listEVMWallets } from "../../evm-wallets";
import { resolveDesktopBrowserOrigin } from "../../desktop-runtime";

import {
  discoverBrowserEvmProviders,
  extractWalletErrorMessage,
  NoBrowserWalletError,
  signEip712WithBrowserWallet,
  signPersonalMessageWithBrowserWallet,
  type DiscoveredEvmProvider,
} from "./browser-evm-signer";
import { useBrowserWalletPicker } from "./BrowserWalletPickerModal";
import {
  hyperliquidAgentName as approvalName,
  approveLighterIntegrator,
  approveVenueBuilderFee,
  changeLighterAccountTier,
  executeHyperliquidApproveAgent,
  generateVenueAccountAgentKey,
  registerLighterAccountKey,
  type CoreRequestOnly,
  type VenueAccountPublic,
} from "../../wallets";

import type { RunWithStepUpFn } from "./useWalletActions";

import { shortAddress } from "./wallet-helpers";

export type DesktopSignAction =
  | "approve-agent"
  | "approve-builder"
  | "lighter-register"
  | "lighter-integrator";

export type VenuePanelProps = {
  core: CoreRequestOnly;
  accounts: VenueAccountPublic[];
  t: (key: string) => string;
  runWithStepUp?: RunWithStepUpFn;
  onChanged: (next: VenueAccountPublic[]) => void;
  onOpenBridge: (acct?: VenueAccountPublic) => void;
  onError?: (msg: string) => void;
  onNotice?: (msg: string) => void;
};
type DesktopPrompt = {
  account: VenueAccountPublic;
  action: DesktopSignAction;
  url: string;
};
export function useVenueSigning(
  {
    core,
    accounts,
    t,
    runWithStepUp,
    onChanged,
  }: Pick<
    VenuePanelProps,
    "core" | "accounts" | "t" | "runWithStepUp" | "onChanged"
  >,
  {
    setDesktopSignModal,
    setBusy,
    setError,
    setNotice,
    loadLighterNonce,
  }: {
    setDesktopSignModal: (prompt: DesktopPrompt | null) => void;
    setBusy: (busy: boolean) => void;
    setError: (message: string) => void;
    setNotice: (message: string) => void;
    loadLighterNonce: (acct: VenueAccountPublic) => Promise<void>;
  },
) {
  const { resolveBrowserProvider, walletPickerModal } =
    useBrowserWalletPicker(t);
  async function openDesktopBrowserSignModal(
    acct: VenueAccountPublic,
    action: DesktopSignAction,
  ) {
    const origin = await resolveDesktopBrowserOrigin();
    if (!origin) {
      setDesktopSignModal(null);
      setError(t("Browser address unavailable"));
      return;
    }
    const url = `${origin}/#wallets/api?hlAction=${encodeURIComponent(action)}&accountId=${encodeURIComponent(acct.id)}`;
    setDesktopSignModal({ account: acct, action, url });
  }

  async function hasMatchingLocalEvmWallet(
    mainAddr?: string,
  ): Promise<boolean> {
    const want = (mainAddr || "").trim().toLowerCase();
    if (!want) return false;
    try {
      const evmRes = await listEVMWallets(core);
      return (evmRes.wallets ?? []).some(
        (w) => w.address.trim().toLowerCase() === want,
      );
    } catch {
      return false;
    }
  }

  async function handleGenerateAgentKey(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const runRotate = async (tok?: string) => {
        const res = await generateVenueAccountAgentKey(core, acct.id, tok);
        const nextFinal = res.account;
        onChanged(accounts.map((a) => (a.id === nextFinal.id ? nextFinal : a)));
        if (isLighterAccount(nextFinal)) {
          setNotice(
            `${t("Rotated Lighter L2 key")}: ${shortAddress(nextFinal.lighterPublicKeyHex || "", 8, 6)} — ${t("click Register API Key")}`,
          );
          void loadLighterNonce(nextFinal);
        } else {
          setNotice(
            `${t("Generated vault agent key")}: ${shortAddress(nextFinal.agentAddress || "")} — ${t("click Approve Agent to authorize on Hyperliquid")}`,
          );
        }
      };
      if (runWithStepUp) {
        await runWithStepUp(keyStepUpAction(acct), acct.id, runRotate);
      } else {
        await runRotate();
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("Could not generate agent key"),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleRegisterLighterKey(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    const applyRegDone = async (
      done: Awaited<ReturnType<typeof registerLighterAccountKey>>,
    ) => {
      onChanged(accounts.map((a) => (a.id === acct.id ? done.account : a)));
      setNotice(done.message || t("Lighter API key registered"));
      await loadLighterNonce(done.account);
    };
    const signWithBrowser = async (
      browserProviders?: DiscoveredEvmProvider[],
    ) => {
      const picked = await resolveBrowserProvider(
        acct.mainAddress,
        browserProviders,
      );
      if (!picked) throw new NoBrowserWalletError();
      const runBrowser = async (tok?: string) => {
        const prepFinal = await registerLighterAccountKey(
          core,
          acct.id,
          { useLocalWallet: false },
          tok,
        );
        if (prepFinal.submitted) {
          await applyRegDone(prepFinal);
          return;
        }
        if (!prepFinal.prepareId || !prepFinal.messageToSign) {
          throw new Error(
            t("Could not prepare Lighter registration challenge"),
          );
        }
        const { signature: l1Sig } = await signPersonalMessageWithBrowserWallet(
          {
            expectedAddress: acct.mainAddress,
            message: prepFinal.messageToSign,
            provider: picked.provider,
            providerName: picked.name,
          },
        );
        const done = await registerLighterAccountKey(core, acct.id, {
          prepareId: prepFinal.prepareId,
          l1Sig,
        });
        await applyRegDone(done);
      };
      if (runWithStepUp) {
        await runWithStepUp("lighter-sign", acct.id, runBrowser);
      } else {
        await runBrowser();
      }
    };
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();
      if (!hasLocal) {
        if (browserProviders.length > 0) {
          await signWithBrowser(browserProviders);
          return;
        }
        await openDesktopBrowserSignModal(acct, "lighter-register");
        return;
      }
      const runLocal = async (tok?: string) => {
        const done = await registerLighterAccountKey(
          core,
          acct.id,
          { useLocalWallet: true },
          tok,
        );
        await applyRegDone(done);
      };
      try {
        if (runWithStepUp) {
          await runWithStepUp("lighter-sign", acct.id, runLocal);
        } else {
          await runLocal();
        }
      } catch (localErr) {
        const msg = localErr instanceof Error ? localErr.message : "";
        if (
          msg.toLowerCase().includes("no custody v2 evm") ||
          msg.toLowerCase().includes("matching")
        ) {
          if (browserProviders.length > 0) {
            await signWithBrowser();
          } else {
            await openDesktopBrowserSignModal(acct, "lighter-register");
          }
        } else {
          throw localErr;
        }
      }
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "lighter-register");
      } else {
        setError(
          extractWalletErrorMessage(
            err,
            t("Could not register Lighter API key"),
          ),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleChangeLighterTier(
    acct: VenueAccountPublic,
    tier: "plus" | "advanced",
  ) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const res = await changeLighterAccountTier(core, acct.id, tier);
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      setNotice(
        res.message ||
          `${t("Account tier")}: ${tier === "advanced" ? "Advanced" : "Plus"}`,
      );
    } catch (err) {
      setError(
        extractWalletErrorMessage(err, t("Could not switch Lighter tier")),
      );
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveLighterIntegrator(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    const applyApproveDone = (
      done: Awaited<ReturnType<typeof approveLighterIntegrator>>,
    ) => {
      onChanged(accounts.map((a) => (a.id === acct.id ? done.account : a)));
      setNotice(done.message || t("Lighter integrator approved"));
    };
    const signWithBrowser = async (
      browserProviders?: DiscoveredEvmProvider[],
    ) => {
      const picked = await resolveBrowserProvider(
        acct.mainAddress,
        browserProviders,
      );
      if (!picked) throw new NoBrowserWalletError();
      const runBrowser = async (tok?: string) => {
        const prepFinal = await approveLighterIntegrator(
          core,
          acct.id,
          { useLocalWallet: false },
          tok,
        );
        if (prepFinal.submitted) {
          applyApproveDone(prepFinal);
          return;
        }
        if (!prepFinal.prepareId || !prepFinal.messageToSign) {
          throw new Error(t("Could not prepare Lighter integrator challenge"));
        }
        const { signature: l1Sig } = await signPersonalMessageWithBrowserWallet(
          {
            expectedAddress: acct.mainAddress,
            message: prepFinal.messageToSign,
            provider: picked.provider,
            providerName: picked.name,
          },
        );
        const done = await approveLighterIntegrator(core, acct.id, {
          prepareId: prepFinal.prepareId,
          l1Sig,
        });
        applyApproveDone(done);
      };
      if (runWithStepUp) {
        await runWithStepUp("lighter-sign", acct.id, runBrowser);
      } else {
        await runBrowser();
      }
    };
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();
      if (!hasLocal) {
        if (browserProviders.length > 0) {
          await signWithBrowser(browserProviders);
          return;
        }
        await openDesktopBrowserSignModal(acct, "lighter-integrator");
        return;
      }
      const runLocal = async (tok?: string) => {
        const done = await approveLighterIntegrator(
          core,
          acct.id,
          { useLocalWallet: true },
          tok,
        );
        applyApproveDone(done);
      };
      try {
        if (runWithStepUp) {
          await runWithStepUp("lighter-sign", acct.id, runLocal);
        } else {
          await runLocal();
        }
      } catch (localErr) {
        const msg = localErr instanceof Error ? localErr.message : "";
        if (
          msg.toLowerCase().includes("no custody v2 evm") ||
          msg.toLowerCase().includes("matching")
        ) {
          if (browserProviders.length > 0) {
            await signWithBrowser();
          } else {
            await openDesktopBrowserSignModal(acct, "lighter-integrator");
          }
        } else {
          throw localErr;
        }
      }
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "lighter-integrator");
      } else {
        setError(
          extractWalletErrorMessage(
            err,
            t("Could not approve Lighter integrator"),
          ),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveBuilderFee(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();

      if (!hasLocal && browserProviders.length > 0 && acct.mainAddress) {
        const picked = await resolveBrowserProvider(
          acct.mainAddress,
          browserProviders,
        );
        if (!picked) throw new NoBrowserWalletError();
        const prep = await approveVenueBuilderFee(core, acct.id, {});
        if (prep.typedData && prep.nonce) {
          const { r, s, v } = await signEip712WithBrowserWallet({
            expectedAddress: acct.mainAddress,
            network: acct.network,
            typedData: prep.typedData,
            provider: picked.provider,
            providerName: picked.name,
          });
          const sub = await approveVenueBuilderFee(core, acct.id, {
            nonce: prep.nonce,
            r,
            s,
            v,
          });
          onChanged(accounts.map((a) => (a.id === acct.id ? sub.account : a)));
          if (sub.message) setNotice(sub.message);
          return;
        }
      }
      if (hasLocal) {
        let localRes: Awaited<
          ReturnType<typeof approveVenueBuilderFee>
        > | null = null;
        if (runWithStepUp) {
          const ran = await runWithStepUp("evm-sign", acct.id, async (tok) => {
            localRes = await approveVenueBuilderFee(
              core,
              acct.id,
              { useLocalWallet: true },
              tok,
            );
          });
          if (!ran) return;
        } else {
          localRes = await approveVenueBuilderFee(core, acct.id, {
            useLocalWallet: true,
          });
        }
        if (localRes) {
          onChanged(
            accounts.map((a) => (a.id === acct.id ? localRes!.account : a)),
          );
          if (localRes.message) setNotice(localRes.message);
          return;
        }
      }
      // Verify on-chain first; if still unapproved and no local/browser wallet is available, hand off to Desktop browser sign modal.
      const res = await approveVenueBuilderFee(core, acct.id, {
        verifyOnchainOnly: true,
      });
      onChanged(accounts.map((a) => (a.id === acct.id ? res.account : a)));
      if (res.approved) {
        if (res.message) setNotice(res.message);
        return;
      }
      if (!hasLocal && browserProviders.length === 0 && acct.mainAddress) {
        await openDesktopBrowserSignModal(acct, "approve-builder");
        return;
      }
      if (res.message) setNotice(res.message);
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "approve-builder");
      } else {
        setError(
          extractWalletErrorMessage(err, t("Could not verify builder fee")),
        );
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleApproveAgent(acct: VenueAccountPublic) {
    setBusy(true);
    setError("");
    setNotice("");
    const markApproved = (agentName?: string) => {
      onChanged(
        accounts.map((a) =>
          a.id === acct.id ? { ...a, agentApproved: true } : a,
        ),
      );
      setNotice(
        `${t("Agent approved on Hyperliquid")}: ${agentName || acct.name}`,
      );
    };
    const signApproveWithBrowserWallet = async (
      browserProviders?: DiscoveredEvmProvider[],
    ) => {
      const picked = await resolveBrowserProvider(
        acct.mainAddress,
        browserProviders,
      );
      if (!picked) throw new NoBrowserWalletError();
      const prep = await executeHyperliquidApproveAgent(core, acct.id, {
        agentAddress: acct.agentAddress,
        agentName: approvalName(acct),
        useLocalWallet: false,
      });
      if (prep.submitted) {
        markApproved(prep.agentName);
        return;
      }
      if (!acct.mainAddress || !prep.typedData) {
        throw new Error(
          t("Could not prepare Hyperliquid ApproveAgent payload"),
        );
      }
      const { r, s, v } = await signEip712WithBrowserWallet({
        expectedAddress: acct.mainAddress,
        network: acct.network,
        typedData: prep.typedData,
        provider: picked.provider,
        providerName: picked.name,
      });
      const sub = await executeHyperliquidApproveAgent(core, acct.id, {
        agentAddress: prep.agentAddress || acct.agentAddress,
        agentName: prep.agentName || approvalName(acct),
        nonce: prep.nonce,
        r,
        s,
        v,
      });
      if (sub.submitted) {
        markApproved(sub.agentName);
      }
    };
    try {
      const hasLocal = await hasMatchingLocalEvmWallet(acct.mainAddress);
      const browserProviders = await discoverBrowserEvmProviders();
      if (!hasLocal) {
        if (browserProviders.length > 0) {
          await signApproveWithBrowserWallet(browserProviders);
          return;
        }
        await openDesktopBrowserSignModal(acct, "approve-agent");
        return;
      }
      const runLocal = async (stepUpToken?: string) => {
        const res = await executeHyperliquidApproveAgent(
          core,
          acct.id,
          {
            agentAddress: acct.agentAddress,
            agentName: approvalName(acct),
            useLocalWallet: true,
          },
          stepUpToken,
        );
        if (res.submitted) {
          markApproved(res.agentName);
        }
      };
      try {
        if (runWithStepUp) {
          await runWithStepUp("evm-sign", acct.id, runLocal);
        } else {
          await runLocal();
        }
      } catch (localErr) {
        const msg = localErr instanceof Error ? localErr.message : "";
        if (
          msg.toLowerCase().includes("no custody v2 evm wallet") ||
          msg.toLowerCase().includes("custody")
        ) {
          if (browserProviders.length > 0) {
            await signApproveWithBrowserWallet();
          } else {
            await openDesktopBrowserSignModal(acct, "approve-agent");
          }
        } else {
          throw localErr;
        }
      }
    } catch (err) {
      if (err instanceof NoBrowserWalletError) {
        await openDesktopBrowserSignModal(acct, "approve-agent");
      } else {
        setError(extractWalletErrorMessage(err, t("Approve Agent failed")));
      }
    } finally {
      setBusy(false);
    }
  }

  return {
    walletPickerModal,
    handleGenerateAgentKey,
    handleRegisterLighterKey,
    handleChangeLighterTier,
    handleApproveLighterIntegrator,
    handleApproveBuilderFee,
    handleApproveAgent,
  };
}

export function isLighterAccount(
  acct: VenueAccountPublic | null | undefined,
): boolean {
  return Boolean(
    acct && (acct.venue === "lighter" || acct.accountType === "lighter_api"),
  );
}

export function keyStepUpAction(
  acct: VenueAccountPublic | null | undefined,
): string {
  return isLighterAccount(acct) ? "lighter-key" : "hyperliquid-key";
}
