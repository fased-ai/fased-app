import { customEndpoint } from "../../ai-connection";
import { cliProbe } from "../../components/CLISetup";
import type { Provider } from "../../state";
import { useUI } from "../../ui-preferences";
import { useEffect, useRef, useState } from "react";
import { useWorkspace } from "../../workspace";
import {
  defaultLocalEndpoint,
  planFailureDetails,
  toggleConnectionEnabled,
  useAIConnection,
  type Connection,
  type CredentialMode,
  type HostCLIStatus,
  type CLIAuthView,
} from "../../ai-connection";
import {
  isCompleteSignInCallback,
  preferDeviceLogin,
  setupRuntimes,
} from "../../provider-signin-ui";
export function useProviderSetup(startNew: boolean) {
  const { t: uiText } = useUI();
  const {
    view: root,
    setView,
    error,
    setError,
    refresh,
    core,
  } = useAIConnection();
  const { setProvidersOpen, providersPreset, clearProvidersPreset, agents } =
    useWorkspace();
  const assignedAccount = agents.activeProfile?.connectionRef || "";
  const [search, setSearch] = useState("");
  const pageHeading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    pageHeading.current?.focus({ preventScroll: true });
    window.scrollTo(0, 0);
  }, []);
  useEffect(() => {
    if (core.mode === "ready") void refresh();
  }, [core.mode, core.instanceId, refresh]);

  const [selected, setSelected] = useState(startNew ? "new" : assignedAccount);
  const selectionChosen = useRef(false);
  const methodChosen = useRef(false);
  useEffect(() => {
    if (!selectionChosen.current && assignedAccount)
      setSelected(assignedAccount);
  }, [assignedAccount]);
  const [newProvider, setNewProvider] = useState("openai");
  const openAIMethod =
    root?.hostClis?.some(
      (c) => c.binary === "codex" && c.installed && c.authenticated,
    ) ||
    preferDeviceLogin(
      core.connection?.location === "remote",
      "openai",
      root?.hostClis?.find(
        (c) => c.provider === "openai" && c.binary === "codex",
      ),
    )
      ? "cli"
      : root?.signInAvailable
        ? "sign-in"
        : "api-key";
  const googleMethod = setupRuntimes("google", root?.hostClis).length
    ? "cli"
    : root?.googleSignInAvailable
      ? "sign-in"
      : "api-key";
  const [newMethod, setNewMethod] = useState("api-key");
  const [cliName, setCliName] = useState("");
  const [cliBinary, setCliBinary] = useState("");
  const [cliBinaryPath, setCliBinaryPath] = useState("");
  const [cliConfigDir, setCliConfigDir] = useState("");
  const [copiedText, setCopiedText] = useState("");
  const copiedTimer = useRef<number | null>(null);
  const [callback, setCallback] = useState("");
  const [review, setReview] = useState<
    "disable" | "remove" | "sign-in-disconnect" | null
  >(null);
  const [editOpen, setEditOpen] = useState(false);
  const [wizardOpen, setWizardOpen] = useState(false);

  useEffect(() => {
    return () => {
      if (copiedTimer.current !== null) {
        window.clearTimeout(copiedTimer.current);
      }
    };
  }, []);

  async function copyText(text: string) {
    try {
      await navigator.clipboard?.writeText?.(text);
      setCopiedText(text);
      if (copiedTimer.current !== null) {
        window.clearTimeout(copiedTimer.current);
      }
      copiedTimer.current = window.setTimeout(() => {
        setCopiedText("");
      }, 1500);
    } catch {
      // Clipboard write unavailable; user can select code directly.
    }
  }

  useEffect(() => {
    if (!providersPreset) return;
    const nextProvider = providersPreset.provider || "openai";
    selectionChosen.current = true;
    methodChosen.current = !!providersPreset.method;
    setSelected("new");
    setNewProvider(nextProvider);
    setGoogleProject("");
    setNewMethod(
      (nextProvider === "anthropic" ? "api-key" : providersPreset.method) ||
        (nextProvider === "google" ? googleMethod : null) ||
        (nextProvider === "local"
          ? "local"
          : nextProvider === "openai"
            ? openAIMethod
            : "api-key"),
    );
    setServerPreset(defaultLocalEndpoint);
    setEndpoint(defaultLocalEndpoint);
    setKey("");
    setPassphrase("");
    setCliName("");
    setCliBinary("");
    setCliBinaryPath("");
    setCliConfigDir("");
    setCallback("");
    clearProvidersPreset();
  }, [providersPreset, clearProvidersPreset, openAIMethod, googleMethod]);
  useEffect(() => {
    if (
      openAIMethod !== "api-key" &&
      !root?.signIn &&
      !methodChosen.current &&
      !providersPreset &&
      (selected === "new" || (!root?.ref && !root?.connections?.length)) &&
      newProvider === "openai" &&
      newMethod !== openAIMethod
    ) {
      setNewMethod(openAIMethod);
    }
  }, [
    openAIMethod,
    root?.signIn,
    root?.ref,
    root?.connections?.length,
    providersPreset,
    selected,
    newProvider,
    newMethod,
  ]);
  useEffect(() => {
    if (!root?.signIn) return;
    selectionChosen.current = true;
    if (root.signIn.ref) {
      setSelected(root.signIn.ref);
    } else {
      setSelected("new");
      setNewProvider(root.signIn.provider);
      setNewMethod("sign-in");
    }
  }, [root?.signIn?.id, root?.signIn?.provider, root?.signIn?.ref]);
  const [googleProject, setGoogleProject] = useState("");
  useEffect(() => {
    if (selected && selected !== "new")
      setGoogleProject(
        root?.connections?.find((a) => a.ref === selected)?.googleProject || "",
      );
  }, [selected, root?.connections]);

  useEffect(() => {
    setEditOpen(false);
    setReview(null);
  }, [selected, core.instanceId, root?.signIn?.id]);

  const view =
    selected === "new" || (!root?.ref && !root?.connections?.length)
      ? root
        ? {
            ...root,
            provider: newProvider,
            authMethod: newMethod as
              "api-key" | "sign-in" | "local" | "oauth" | "cli",
            ref: "",
            locked: true,
            planPaused: false,
            planFailure: "",
            taskAccess: undefined,
          }
        : null
      : selected
        ? (root?.connections?.find((a) => a.ref === selected) ?? null)
        : root?.ref
          ? root
          : (root?.connections?.[0] ?? root);
  const [key, setKey] = useState("");
  const [endpoint, setEndpoint] = useState(defaultLocalEndpoint);
  const [serverPreset, setServerPreset] = useState(defaultLocalEndpoint);
  const [workspace, setWorkspace] = useState("");
  useEffect(() => {
    setWorkspace(view?.workspace || "");
  }, [selected, core.instanceId, view?.workspace]);
  const [passphrase, setPassphrase] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    setKey("");
    setPassphrase("");
    setCallback("");
  }, [core.instanceId]);
  const provider =
    view?.provider || (selected && selected !== "new" ? "" : newProvider);
  const isLocal = provider === "local";
  const custom = customEndpoint(provider);
  useEffect(() => {
    setEndpoint(
      (isLocal || custom) && view?.ref
        ? view.locked
          ? ""
          : view.endpoint || ""
        : isLocal
          ? serverPreset
          : custom
            ? ""
            : defaultLocalEndpoint,
    );
  }, [
    core.instanceId,
    selected,
    isLocal,
    custom,
    provider,
    view?.ref,
    view?.locked,
    view?.endpoint,
    serverPreset,
  ]);
  const catalogProvider = root?.catalog?.providers.find(
    (p) => p.id === provider,
  );
  const providerFamily = catalogProvider?.family || provider;
  const regionalProviders =
    root?.catalog?.providers.filter(
      (p) => p.family && p.family === catalogProvider?.family,
    ) || [];
  const providerName =
    root?.catalog?.providers.find((p) => p.id === catalogProvider?.family)
      ?.name ||
    catalogProvider?.name ||
    (isLocal ? uiText("Server") : uiText("Providers"));
  const method = isLocal
    ? "local"
    : view?.ref
      ? view.authMethod === "oauth"
        ? "sign-in"
        : view.authMethod || "api-key"
      : newMethod;
  const signIn = root?.signIn;
  const providerClis: HostCLIStatus[] = view?.ref
    ? (root?.hostClis ?? []).filter(
        (c) =>
          c.provider === provider && (!view.binary || c.binary === view.binary),
      )
    : setupRuntimes(provider, root?.hostClis);
  const cliStatus: HostCLIStatus | undefined = view?.ref
    ? providerClis.find((c) => !view.binary || c.binary === view.binary) ||
      providerClis[0]
    : (cliBinary
        ? providerClis.find((c) => c.binary === cliBinary)
        : undefined) ||
      providerClis.find((c) => c.installed && c.authenticated) ||
      providerClis.find((c) => c.installed) ||
      providerClis[0];
  const cliAuth: CLIAuthView | null = root?.cliAuth ?? null;
  const cliAuthLabel = cliAuth
    ? root?.hostClis?.find(
        (c) => c.provider === cliAuth.provider && c.binary === cliAuth.binary,
      )?.label ||
      root?.hostClis?.find((c) => c.provider === cliAuth.provider)?.label ||
      cliAuth.binary
    : "";
  const signInAvailable =
    provider === "google"
      ? root?.googleSignInAvailable === true
      : root?.signInAvailable === true;
  const pausedFailure = view?.planPaused
    ? planFailureDetails(view.planFailure || "")
    : null;
  const hasSignIn = root?.catalog?.providers
    .find((p) => p.id === provider)
    ?.methods.some((m) => m.id === "sign-in");
  const servers =
    root?.catalog?.providers.find((p) => p.id === "local")?.servers ?? [];
  const server = servers.find((s) => s.endpoint === endpoint);
  const apiMode =
    view?.credentialModes?.includes(provider as CredentialMode) ?? false;
  const needsPassphrase = view?.ref
    ? !view.osProtected
    : !root?.osVaultAvailable;
  const signInReady = signIn
    ? signIn.remote
      ? !!callback.trim()
      : signIn.state === "callback-ready"
    : false;
  const statusText = view?.ref
    ? `${uiText(view.disabled ? "Disabled" : view.planPaused ? "Paused" : view.locked ? "Locked" : "Connected")} · ${uiText(core.connection?.location === "remote" ? "Remote server" : "This computer")}`
    : uiText(
        root && !view && selected && selected !== "new"
          ? "Unavailable"
          : "No connection saved",
      );

  async function pasteCallback() {
    try {
      const text = await navigator.clipboard?.readText?.();
      if (text) setCallback(text);
    } catch {
      // Clipboard read not granted; user can paste directly into Redirect URL.
    }
  }

  async function change(action: string) {
    if (!view) {
      setError(uiText("Previous connection unavailable"));
      return;
    }
    selectionChosen.current = true;
    const hadConnections = !!(root?.ref || root?.connections?.length);
    setBusy(true);
    setError("");
    const secret = passphrase,
      credential = key;
    setKey("");
    setPassphrase("");
    try {
      const command = {
        action: action === "save" && selected === "new" ? "add" : action,
        ref: view?.ref ?? "",
        ...(["save", "unlock", "remove"].includes(action) && needsPassphrase
          ? { passphrase: secret }
          : {}),
        ...(action === "save"
          ? {
              provider,
              ...(provider === "anthropic" && workspace ? { workspace } : {}),
              ...(isLocal || custom
                ? {
                    endpoint,
                    server: isLocal && !view.ref ? server?.id : undefined,
                    ...(credential ? { key: credential } : {}),
                  }
                : { key: credential }),
              credentialMode: isLocal
                ? "local"
                : custom || apiMode
                  ? provider
                  : "test",
            }
          : {}),
      };
      const signInCommand =
        action === "sign-in-start"
          ? {
              action,
              provider,
              ...(provider === "google" ? { googleProject } : {}),
              ref: view.ref,
              remote: core.connection?.location === "remote",
            }
          : action === "sign-in-complete"
            ? {
                action,
                signInId: signIn?.id,
                callback: callback.trim() || undefined,
                ...(needsPassphrase ? { passphrase: secret } : {}),
              }
            : action === "sign-in-cancel"
              ? { action, signInId: signIn?.id }
              : {
                  action,
                  ref: view.ref,
                  ...(needsPassphrase ? { passphrase: secret } : {}),
                };
      const selectedBinary =
        cliAuth?.binary ||
        (provider === "google" || providerClis.length > 1
          ? cliStatus?.binary
          : "");
      const connectRef = cliAuth ? cliAuth.ref : view.ref;
      const useFields = !cliAuth;
      const cliCommand =
        action === "cli-probe"
          ? cliProbe(cliStatus?.binary, cliBinaryPath, cliConfigDir)
          : action === "cli-install"
            ? {
                action: "cli-install",
                provider: cliAuth?.provider || provider,
                ...(selectedBinary ? { binary: selectedBinary } : {}),
                ...(view.ref ? { ref: view.ref } : {}),
              }
            : action === "cli-auth-start"
              ? {
                  action: "cli-auth-start",
                  provider: cliAuth?.provider || provider,
                  ...(selectedBinary ? { binary: selectedBinary } : {}),
                  ...(view.ref ? { ref: view.ref } : {}),
                }
              : action === "cli-auth-cancel"
                ? { action: "cli-auth-cancel", signInId: cliAuth?.id }
                : {
                    action: "cli-connect",
                    ...(cliAuth ? { signInId: cliAuth.id } : {}),
                    provider: cliAuth?.provider || provider,
                    ...(selectedBinary ? { binary: selectedBinary } : {}),
                    ...(connectRef ? { ref: connectRef } : {}),
                    ...(useFields && cliName.trim()
                      ? { name: cliName.trim() }
                      : {}),
                    ...(useFields && cliBinaryPath.trim()
                      ? { binaryPath: cliBinaryPath.trim() }
                      : {}),
                    ...(useFields && cliConfigDir.trim()
                      ? { configDir: cliConfigDir.trim() }
                      : {}),
                    ...(needsPassphrase ? { passphrase: secret } : {}),
                  };
      let next = await core.request<Connection>(
        "ai/connection",
        "POST",
        action.startsWith("sign-in-")
          ? signInCommand
          : action.startsWith("cli-")
            ? cliCommand
            : command,
      );
      if (action === "cli-install") {
        setView(next);
        const checked = next.hostClis?.find((c) => c.binary === "codex");
        if (
          !view.ref &&
          checked?.installed &&
          !checked.authenticated &&
          !checked.problem
        ) {
          next = await core.request<Connection>("ai/connection", "POST", {
            action: "cli-auth-start",
            provider: "openai",
            binary: "codex",
            ...(view.ref ? { ref: view.ref } : {}),
          });
        }
      }
      if (
        action !== "sign-in-start" &&
        action !== "sign-in-cancel" &&
        action !== "cli-probe" &&
        action !== "cli-install" &&
        action !== "cli-auth-start" &&
        action !== "cli-auth-cancel"
      ) {
        setSelected(next.ref);
        setCallback("");
      }
      if (
        action === "save" ||
        action === "remove" ||
        action === "sign-in-disconnect" ||
        action === "sign-in-start" ||
        action === "cli-connect"
      ) {
        setEditOpen(false);
        setCliName("");
        setCliBinaryPath("");
        setCliConfigDir("");
      }
      const refreshed = next.connections
        ? next
        : await core.request<Connection>("ai/connection");
      setView(refreshed);
      window.dispatchEvent(new Event("ai-connection-changed"));
      if (
        !hadConnections &&
        (action === "save" ||
          action === "sign-in-complete" ||
          action === "cli-connect")
      ) {
        const activeProfile = agents.activeProfile;
        const added =
          refreshed.connections?.find((a) => a.ref === next.ref) ??
          (refreshed.ref === next.ref ? refreshed : next);
        if (
          activeProfile &&
          activeProfile.provider === "none" &&
          added?.ref &&
          added.provider &&
          !added.locked
        ) {
          const models =
            added.catalog?.models ?? refreshed.catalog?.models ?? [];
          const firstModel =
            models.find(
              (m) =>
                m.connectionRef === added.ref && m.selectable && m.recommended,
            )?.id ??
            models.find((m) => m.connectionRef === added.ref && m.selectable)
              ?.id ??
            models.find((m) => m.provider === added.provider && m.recommended)
              ?.id ??
            "";
          void agents
            .updateProfile(activeProfile.id, {
              name: activeProfile.name,
              persona: activeProfile.persona,
              provider: added.provider as Provider,
              connectionRef: added.ref,
              model: firstModel,
            })
            .catch(() => {});
        }
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Credential operation failed");
      if (action === "sign-in-complete") {
        try {
          setView(await core.request<Connection>("ai/connection"));
        } catch {}
      }
    } finally {
      setBusy(false);
    }
  }

  const autoCompletedSignIn = useRef("");
  const autoAttemptedCallback = useRef("");
  const autoConnectedCliAuth = useRef("");
  const autoCompleteFn = useRef(change);
  autoCompleteFn.current = change;
  useEffect(() => {
    if (!signIn || signIn.remote || signIn.state !== "waiting") return;
    const timer = window.setInterval(() => {
      void refresh();
    }, 1000);
    return () => clearInterval(timer);
  }, [signIn?.id, signIn?.remote, signIn?.state, refresh]);
  useEffect(() => {
    if (
      !cliAuth ||
      (cliAuth.state !== "starting" && cliAuth.state !== "awaiting-code")
    ) {
      return;
    }
    const timer = window.setInterval(() => {
      void refresh();
    }, 2000);
    return () => clearInterval(timer);
  }, [cliAuth?.id, cliAuth?.state, refresh]);
  useEffect(() => {
    if (!cliAuth) {
      autoConnectedCliAuth.current = "";
      return;
    }
    if (
      cliAuth.state === "authenticated" &&
      !needsPassphrase &&
      !busy &&
      autoConnectedCliAuth.current !== cliAuth.id
    ) {
      autoConnectedCliAuth.current = cliAuth.id;
      void autoCompleteFn.current("cli-connect");
    }
  }, [cliAuth?.id, cliAuth?.state, needsPassphrase, busy]);
  useEffect(() => {
    if (!signIn) {
      autoCompletedSignIn.current = "";
      autoAttemptedCallback.current = "";
      return;
    }
    if (needsPassphrase || busy) return;
    if (
      !signIn.remote &&
      signIn.state === "callback-ready" &&
      autoCompletedSignIn.current !== signIn.id
    ) {
      autoCompletedSignIn.current = signIn.id;
      void autoCompleteFn.current("sign-in-complete");
      return;
    }
    const trimmed = callback.trim();
    const attemptKey = `${signIn.id}:${trimmed}`;
    if (
      signIn.remote &&
      trimmed &&
      isCompleteSignInCallback(signIn.provider, trimmed) &&
      autoAttemptedCallback.current !== attemptKey
    ) {
      autoAttemptedCallback.current = attemptKey;
      void autoCompleteFn.current("sign-in-complete");
    }
  }, [
    signIn?.id,
    signIn?.provider,
    signIn?.remote,
    signIn?.state,
    callback,
    needsPassphrase,
    busy,
  ]);

  function chooseProvider(id: string) {
    selectionChosen.current = true;
    methodChosen.current = false;
    setSelected("new");
    setNewProvider(id);
    setGoogleProject("");
    setCliName("");
    setNewMethod(
      id === "google"
        ? googleMethod
        : id === "local"
          ? "local"
          : id === "openai"
            ? openAIMethod
            : "api-key",
    );
    setServerPreset(defaultLocalEndpoint);
    setEndpoint(defaultLocalEndpoint);
    setKey("");
    setPassphrase("");
    setCallback("");
    setCliBinary("");
    setCliBinaryPath("");
    setCliConfigDir("");
  }

  async function toggleAccountEnabled(ref: string, disabled: boolean) {
    setBusy(true);
    try {
      await toggleConnectionEnabled(
        core,
        root,
        setView,
        setError,
        ref,
        disabled,
      );
    } finally {
      setBusy(false);
    }
  }

  return {
    copyText,
    pasteCallback,
    change,
    chooseProvider,
    toggleAccountEnabled,
    review,
    setReview,
    uiText,
    root,
    error,
    refresh,
    core,
    setProvidersOpen,
    search,
    setSearch,
    pageHeading,
    selected,
    setSelected,
    selectionChosen,
    methodChosen,
    setNewProvider,
    newMethod,
    setNewMethod,
    cliName,
    setCliName,
    setCliBinary,
    cliBinaryPath,
    setCliBinaryPath,
    cliConfigDir,
    setCliConfigDir,
    copiedText,
    callback,
    setCallback,
    editOpen,
    setEditOpen,
    wizardOpen,
    setWizardOpen,
    googleProject,
    setGoogleProject,
    view,
    key,
    setKey,
    endpoint,
    setEndpoint,
    setServerPreset,
    workspace,
    setWorkspace,
    passphrase,
    setPassphrase,
    busy,
    provider,
    isLocal,
    custom,
    catalogProvider,
    providerFamily,
    regionalProviders,
    providerName,
    method,
    signIn,
    providerClis,
    cliStatus,
    cliAuth,
    cliAuthLabel,
    signInAvailable,
    pausedFailure,
    hasSignIn,
    server,
    needsPassphrase,
    signInReady,
    statusText,
  };
}
export type ProviderSetup = ReturnType<typeof useProviderSetup>;
