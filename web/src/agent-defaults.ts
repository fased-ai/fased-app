import { isProvider } from "./state";
type AgentDefaults = { provider: string; model: string };
type Access = {
  ref?: string;
  provider?: string;
  locked: boolean;
  model?: string;
} | null;
// Empty preferences mean explicit Demo mode. Unavailable provider preferences
// never become Demo or a different model. Permission remains server-enforced.
export function agentReplyDefaults(agent: AgentDefaults, access: Access) {
  if (
    agent.provider === "none" &&
    (!agent.model || agent.model === "fixture-openai-v1")
  )
    return { connectionRef: "", model: "", ready: true };
  return {
    connectionRef: agent.provider !== "none" ? access?.ref || "" : "",
    model: agent.model,
    ready:
      isProvider(agent.provider) &&
      agent.provider !== "none" &&
      (access?.provider || "openai") === agent.provider &&
      !!agent.model &&
      !!access?.ref &&
      !access.locked &&
      access.model === agent.model,
  };
}

// A deliberate provider change starts with that provider's admitted model.
// Never retain a model belonging to the previous provider.
export function modelForProviderChange(
  provider: string,
  account?: {
    ref?: string;
    provider?: string;
    locked?: boolean;
    disabled?: boolean;
    planPaused?: boolean;
    catalog?: {
      models: {
        connectionRef: string;
        provider: string;
        selectable: boolean;
        recommended: boolean;
        id: string;
      }[];
    };
  } | null,
) {
  if (
    provider === "none" ||
    !account?.ref ||
    account.provider !== provider ||
    account.locked ||
    account.disabled ||
    account.planPaused
  )
    return "";
  const choices = account.catalog?.models.filter(
    (m) =>
      m.provider === provider &&
      m.connectionRef === account.ref &&
      m.selectable,
  );
  return choices?.find((m) => m.recommended)?.id ?? choices?.[0]?.id ?? "";
}
