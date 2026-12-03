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

export type OpenAIAdmission = {
  state: string;
  wireSha256: string;
  accessAt: number;
  countedAt: number;
  inputTokens: number;
  modelRecordSha256: string;
  countPayloadSha256: string;
  countResponseSha256: string;
  generationAttempted: boolean;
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
  loginCommand: string;
  installHint: string;
  models?: string[];
};

export type CLIAuthView = {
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
  catalog?: {
    version: number;
    state?: string;
    policy?: string;
    providers: {
      id: string;
      name: string;
      methods: { id: string; name: string }[];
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
      availability: string;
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
    const timer = window.setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      load();
    }, 15000);
    return () => {
      generation.current++;
      clearInterval(timer);
      window.removeEventListener("ai-connection-changed", load);
      window.removeEventListener("focus", load);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [enabled, refresh, core.mode, core.instanceId]);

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
  { hex: "#E5476A", cssVar: "--swatch-coral", name: "Coral" },
  { hex: "#27c5da", cssVar: "--swatch-cyan", name: "Cyan" },
  { hex: "#64748B", cssVar: "--swatch-violet", name: "Slate" },
  { hex: "#5be0a5", cssVar: "--swatch-ok", name: "Mint" },
  { hex: "#f3c677", cssVar: "--swatch-warn", name: "Amber" },
  { hex: "#3b82f6", cssVar: "--swatch-blue", name: "Blue" },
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
