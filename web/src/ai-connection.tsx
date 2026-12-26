import { catalogCheckAt } from "./provider-signin-ui";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
} from "react";
import { useCore } from "./core";
import type { Provider } from "./state";

export type OpenAIModelPolicy = {
  provider?: string;
  wireVersion?: string;
  apiVersion?: string;
  billableOutputTokens?: number;
  maxRequestBudgetMicrousd?: number;
  reasoning?: string;
  cacheMode?: string;
  id: string;
  model: string;
  reviewedAt: number;
  expiresAt: number;
  inputMicrousdPerMillion: number;
  cachedMicrousdPerMillion: number;
  outputMicrousdPerMillion: number;
  contextTokens: number;
  outputTokens: number;
  modelSource: string;
  tariffSource: string;
  tokenSource: string;
};

export function isPlanPolicy(policy?: OpenAIModelPolicy) {
  return policy?.wireVersion === "openai-signin-v2";
}

export function isUnmeteredPolicy(policy?: OpenAIModelPolicy) {
  return (
    isPlanPolicy(policy) ||
    (policy?.provider === "ollama-cloud" &&
      policy.wireVersion === "ollama-cloud-chat-v1") ||
    (policy?.provider === "kimi-code" &&
      policy.wireVersion === "kimi-code-chat-v1") ||
    (policy?.wireVersion === "local-responses-v1" &&
      policy.provider === "local")
  );
}

export function hasReportedProviderUsage(costBasis?: string) {
  return (
    costBasis === "chatgpt-plan-reported-usage" ||
    costBasis === "local-reported-usage" ||
    costBasis === "kimi-code-reported-usage" ||
    costBasis === "ollama-cloud-reported-usage"
  );
}

export function planFailureDetails(failure: string) {
  const local = failure.startsWith(
    "Local model request stopped. Diagnostics: ",
  );
  const ollama = failure.startsWith(
    "Ollama Cloud request stopped. Diagnostics: ",
  );
  const kimi = failure.startsWith("Kimi Code request stopped. Diagnostics: ");
  const prefix = ollama
    ? "Ollama Cloud request stopped. Diagnostics: "
    : kimi
      ? "Kimi Code request stopped. Diagnostics: "
      : local
        ? "Local model request stopped. Diagnostics: "
        : "OpenAI plan request stopped. Diagnostics: ";
  if (!failure.startsWith(prefix)) return null;
  const details = failure.slice(prefix.length);
  let status = 0;
  let code = "";
  try {
    const value = JSON.parse(details);
    if (Number.isInteger(value?.status)) status = value.status;
    if (typeof value?.code === "string") code = value.code.slice(0, 128);
  } catch {
    // Retain diagnostics for inspection; never expose them as the status label.
  }
  const summary =
    status === 429 || /rate_limit|quota|usage_limit/.test(code)
      ? "ChatGPT limit reached"
      : status === 401 || /authentication|invalid_token/.test(code)
        ? "Reconnect required"
        : status === 403 || /scope|permission|access_denied/.test(code)
          ? "Plan access unavailable"
          : code === "context_length_exceeded"
            ? "Input too long"
            : code === "model_not_found"
              ? "Model unavailable"
              : status === 408 || status === 504 || /timeout/.test(code)
                ? "Request timed out"
                : status >= 500
                  ? "ChatGPT unavailable"
                  : "ChatGPT request failed";
  return {
    summary:
      (local || kimi || ollama) && summary.startsWith("ChatGPT")
        ? summary.replace(
            "ChatGPT",
            ollama ? "Ollama Cloud" : kimi ? "Kimi Code" : "Local model",
          )
        : summary,
    details,
  };
}

export function customEndpoint(id: string) {
  return id === "compatible" || id === "private-gpu";
}
export function endpointHint(id: string) {
  return id === "private-gpu"
    ? "https://gpu.your-network.ts.net/v1"
    : "https://api.example.com/v1";
}

export type CredentialMode =
  Exclude<Provider, "none"> | "test" | "openai-signin" | "google-oauth" | "cli";

export type HostCLIStatus = {
  provider: string;
  binary: string;
  label: string;
  transport?: "cli" | "acp";
  version?: string;
  binaryPath?: string;
  installed: boolean;
  authenticated: boolean;
  account?: string;
  supportsDevice: boolean;
  canAutoInstall?: boolean;
  managed?: boolean;
  problem?: string;
  loginCommand: string;
  installHint: string;
  models?: string[];
};

export type CLIAuthView = {
  ref?: string;
  id: string;
  provider: string;
  binary: string;
  state: "starting" | "awaiting-code" | "authenticated" | "failed";
  verificationUrl?: string;
  userCode?: string;
  message?: string;
  expiresAt: number;
};

export type Connection = {
  roles?: import("./ai-routes").Roles;
  roleError?: boolean;
  capabilities?: {
    destination: string;
    chat: boolean;
    taskCandidate: boolean;
    researchCandidate?: boolean;
    reason?: string;
    taskReason?: string;
    pricing: string;
    usage: string;
  };
  authMethod?: "api-key" | "sign-in" | "local" | "oauth" | "cli";
  endpoint?: string;
  googleProject?: string;
  workspace?: string;
  googleSignInAvailable?: boolean;
  disabled?: boolean;
  binary?: string;
  binaryPath?: string;
  configDir?: string;
  shadowHome?: string;
  launchArgs?: string;
  accentColor?: string;
  cliVersion?: string;
  mcpBridgeEnabled?: boolean;
  planUse?: boolean;
  planPaused?: boolean;
  planFailure?: string;
  signInAvailable?: boolean;
  signIn?: {
    id: string;
    ref?: string;
    provider: string;
    state: "waiting" | "callback-ready";
    url: string;
    expiresAt: number;
    remote: boolean;
  };
  hostClis?: HostCLIStatus[];
  cliAuth?: CLIAuthView | null;
  provider?: string;
  name?: string;
  connections?: Connection[];
  researchModels?: NonNullable<Connection["catalog"]>["models"];
  catalog?: {
    source?: string;
    rateWindows?: {
      usedPercent: number;
      windowDurationMins: number;
      resetsAt: number;
    }[];
    fetchedAt?: number;
    expiresAt?: number;
    version: number;
    state?: string;
    policy?: string;
    providers: {
      id: string;
      name: string;
      methods: { id: string; name: string }[];
      capabilities?: {
        version: number;
        protocol: string;
        destination: string;
        platform: string;
        spendLimits?: boolean;
        runtimes?: string[];
        discovery: string;
        reviewedAt: number;
        provenance: string;
        retention: string;
        taskMethod?: string;
      };
      route?: string;
      family?: string;
      servers?: { id: string; name: string; endpoint: string }[];
    }[];
    models: {
      id: string;
      name: string;
      tier?: string;
      policy?: OpenAIModelPolicy;
      provider: string;
      method: string;
      connectionRef: string;
      recommended: boolean;
      selectable: boolean;
      disabled?: boolean;
      availability: string;
      replacement?: string;
    }[];
  };
  credentialMode?: CredentialMode;
  credentialModes?: CredentialMode[];
  osVaultAvailable?: boolean;
  osProtected?: boolean;
  admissionPolicy: OpenAIModelPolicy;
  ref: string;
  model: string;
  locked: boolean;
  unlockExpires: number;
  testOnly: boolean;
  liveCallsEnabled: boolean;
};

export type AIConnectionContextValue = {
  view: Connection | null;
  setView: Dispatch<SetStateAction<Connection | null>>;
  error: string;
  setError: Dispatch<SetStateAction<string>>;
  refresh: () => Promise<Connection | null>;
  core: ReturnType<typeof useCore>;
};

const AIConnectionContext = createContext<AIConnectionContextValue | null>(
  null,
);

function useAIConnectionState(enabled: boolean): AIConnectionContextValue {
  const core = useCore();
  const [view, setView] = useState<Connection | null>(null);
  const [error, setError] = useState("");
  const generation = useRef(0);
  const refresh = useCallback(async () => {
    const epoch = ++generation.current;
    try {
      const next = await core.request<Connection>("ai/connection");
      if (epoch === generation.current) {
        setView(next);
        setError("");
      }
      return next;
    } catch {
      if (epoch === generation.current) {
        setView(null);
        setError("Connection unavailable");
      }
      return null;
    }
  }, [core.request]);

  useEffect(() => {
    if (!enabled) return;
    setView(null);
    setError("");
    if (core.mode !== "ready") return;
    const load = () => {
      void refresh();
    };
    const onVisibility = () => {
      if (typeof document !== "undefined" && !document.hidden) {
        load();
      }
    };
    load();
    window.addEventListener("ai-connection-changed", load);
    window.addEventListener("focus", load);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      generation.current++;
      window.removeEventListener("ai-connection-changed", load);
      window.removeEventListener("focus", load);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [enabled, refresh, core.mode, core.instanceId]);

  // Discovery runs asynchronously after the vault opens. Read the result
  // without triggering inference or keeping a failed account polling forever.
  const checkAt =
    enabled && core.mode === "ready" && view
      ? catalogCheckAt(
          view.connections?.length ? view.connections : [view],
          Date.now() / 1000,
        )
      : Infinity;
  useEffect(() => {
    if (!Number.isFinite(checkAt)) return;
    let cancelled = false;
    let remaining = 12;
    let timer: number;
    const read = async () => {
      const next = document.hidden ? null : await refresh();
      if (cancelled || !next) return;
      const now = Date.now() / 1000;
      const due = catalogCheckAt(
        next.connections?.length ? next.connections : [next],
        now,
        --remaining <= 0,
      );
      if (due === 0) timer = window.setTimeout(read, 3000);
      else if (Number.isFinite(due) && remaining <= 0) {
        remaining = 12;
        timer = window.setTimeout(read, (due - now) * 1000 + 250);
      }
    };
    timer = window.setTimeout(
      read,
      checkAt === 0 ? 3000 : Math.max(0, checkAt * 1000 - Date.now() + 250),
    );
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [checkAt, refresh, core.instanceId]);
  return { view, setView, error, setError, refresh, core };
}

export function AIConnectionProvider({ children }: { children: ReactNode }) {
  const value = useAIConnectionState(true);
  return (
    <AIConnectionContext.Provider value={value}>
      {children}
    </AIConnectionContext.Provider>
  );
}

export const defaultLocalEndpoint = "http://127.0.0.1:11434/v1";

export const PROVIDER_API_KEY_URLS: Record<string, string> = {
  openai: "https://platform.openai.com/api-keys",
  anthropic: "https://console.anthropic.com/settings/keys",
  google: "https://aistudio.google.com/apikey",
  xai: "https://console.x.ai",
  openrouter: "https://openrouter.ai/settings/keys",
};

export const ACCENT_SWATCHES = [
  { hex: "#e5476a", cssVar: "--swatch-coral", name: "Coral" },
  { hex: "#33a9b8", cssVar: "--swatch-cyan", name: "Cyan" },
  { hex: "#6f7889", cssVar: "--swatch-violet", name: "Slate" },
  { hex: "#2fb88c", cssVar: "--swatch-ok", name: "Mint" },
  { hex: "#d4a24c", cssVar: "--swatch-warn", name: "Amber" },
  { hex: "#d98466", cssVar: "--swatch-blue", name: "Warm" },
] as const;

export async function toggleConnectionEnabled(
  core: ReturnType<typeof useCore>,
  previous: Connection | null,
  setView: Dispatch<SetStateAction<Connection | null>>,
  setError: Dispatch<SetStateAction<string>>,
  ref: string,
  disabled: boolean,
): Promise<boolean> {
  if (previous) {
    setView({
      ...previous,
      ...(previous.ref === ref ? { disabled } : {}),
      connections: previous.connections?.map((c) =>
        c.ref === ref ? { ...c, disabled } : c,
      ),
    });
  }
  setError("");
  try {
    const next = await core.request<Connection>("ai/connection", "POST", {
      action: "set-enabled",
      ref,
      disabled,
    });
    const refreshed = next.connections
      ? next
      : await core.request<Connection>("ai/connection");
    setView(refreshed);
    window.dispatchEvent(new Event("ai-connection-changed"));
    return true;
  } catch (e) {
    if (previous) setView(previous);
    setError(e instanceof Error ? e.message : "Could not save connection");
    return false;
  }
}

export function useAIConnection(): AIConnectionContextValue {
  const shared = useContext(AIConnectionContext);
  const fallback = useAIConnectionState(shared === null);
  return shared ?? fallback;
}
