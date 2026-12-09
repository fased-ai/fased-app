import type {
  AgentApproval,
  AgentCompactResult,
  AgentProfileV2,
  AgentProfileV2Input,
  AgentThread,
  AgentThreadDetail,
  AgentV2CoreClient,
  AgentV2Memory,
  AgentV2UsageSummary,
  MCPDiscovery,
  ModelManifestStatus,
  SSEFrame,
  TaskThreadLinks,
} from "./agents-v2-types";

export function listThreadsV2(
  core: Pick<AgentV2CoreClient, "request">,
  profileId: string,
  includeArchived = false,
) {
  const qs = new URLSearchParams();
  if (profileId) qs.set("profileId", profileId);
  if (includeArchived) qs.set("archived", "1");
  return core.request<{ threads: AgentThread[] }>(
    `agents/v2/threads?${qs.toString()}`,
  );
}

export function listTaskThreadsV2(
  core: Pick<AgentV2CoreClient, "request">,
  profileId: string,
) {
  const qs = new URLSearchParams();
  if (profileId) qs.set("profileId", profileId);
  return core.request<TaskThreadLinks>(
    `agents/v2/task-threads?${qs.toString()}`,
  );
}

export function getModelManifestV2(core: Pick<AgentV2CoreClient, "request">) {
  return core.request<ModelManifestStatus>("agents/v2/model-manifest");
}

export function saveModelManifestV2(
  core: Pick<AgentV2CoreClient, "request">,
  payload: { url?: string; manifest?: unknown; source?: string },
) {
  return core.request<ModelManifestStatus>(
    "agents/v2/model-manifest",
    "PUT",
    payload,
  );
}

export function clearModelManifestV2(core: Pick<AgentV2CoreClient, "request">) {
  return core.request<ModelManifestStatus>(
    "agents/v2/model-manifest",
    "DELETE",
  );
}

export function getMCPDiscovery(core: Pick<AgentV2CoreClient, "request">) {
  return core.request<MCPDiscovery>("mcp");
}

export function createThreadV2(
  core: Pick<AgentV2CoreClient, "request">,
  input: {
    profileId?: string;
    title?: string;
    connectionRef?: string;
    model?: string;
  },
) {
  return core.request<{ thread: AgentThread }>(
    "agents/v2/threads",
    "POST",
    input,
  );
}

export function getThreadV2(
  core: Pick<AgentV2CoreClient, "request">,
  threadId: string,
) {
  return core.request<AgentThreadDetail>(
    `agents/v2/threads/${encodeURIComponent(threadId)}`,
  );
}

export function updateThreadV2(
  core: Pick<AgentV2CoreClient, "request">,
  threadId: string,
  patch: {
    title?: string;
    archived?: boolean;
    connectionRef?: string;
    model?: string;
  },
) {
  return core.request<{ thread: AgentThread }>(
    `agents/v2/threads/${encodeURIComponent(threadId)}`,
    "PATCH",
    patch,
  );
}

export function deleteThreadV2(
  core: Pick<AgentV2CoreClient, "request">,
  threadId: string,
) {
  return core.request<{ deleted: boolean }>(
    `agents/v2/threads/${encodeURIComponent(threadId)}`,
    "DELETE",
  );
}

export function searchMemoriesV2(
  core: Pick<AgentV2CoreClient, "request">,
  params: {
    profileId?: string;
    q?: string;
    limit?: number;
    excludeDrafts?: boolean;
  } = {},
) {
  const qs = new URLSearchParams();
  if (params.profileId) qs.set("profileId", params.profileId);
  if (params.q) qs.set("q", params.q);
  if (params.limit) qs.set("limit", String(params.limit));
  if (params.excludeDrafts) qs.set("excludeDrafts", "1");
  return core.request<{ memories: AgentV2Memory[] }>(
    `agents/v2/memories?${qs.toString()}`,
  );
}

export function createMemoryV2(
  core: Pick<AgentV2CoreClient, "request">,
  input: {
    profileId?: string;
    scope?: string;
    title?: string;
    content: string;
    tags?: string;
    pinned?: boolean;
  },
) {
  return core.request<{ memory: AgentV2Memory }>(
    "agents/v2/memories",
    "POST",
    input,
  );
}

export function updateMemoryV2(
  core: Pick<AgentV2CoreClient, "request">,
  id: string,
  patch: {
    title?: string;
    content?: string;
    tags?: string;
    pinned?: boolean;
    scope?: string;
  },
) {
  return core.request<{ memory: AgentV2Memory }>(
    `agents/v2/memories/${encodeURIComponent(id)}`,
    "PATCH",
    patch,
  );
}

export function deleteMemoryV2(
  core: Pick<AgentV2CoreClient, "request">,
  id: string,
) {
  return core.request<{ deleted: boolean }>(
    `agents/v2/memories/${encodeURIComponent(id)}`,
    "DELETE",
  );
}

export function compactThreadV2(
  core: Pick<AgentV2CoreClient, "request">,
  threadId: string,
  keepRecent?: number,
) {
  return core.request<AgentCompactResult>(
    `agents/v2/threads/${encodeURIComponent(threadId)}/compact`,
    "POST",
    keepRecent !== undefined ? { keepRecent } : {},
  );
}

export function getUsageV2(
  core: Pick<AgentV2CoreClient, "request">,
  params: { profileId?: string; days?: number } = {},
) {
  const qs = new URLSearchParams();
  if (params.profileId) qs.set("profileId", params.profileId);
  if (params.days !== undefined) qs.set("days", String(params.days));
  const suffix = qs.toString();
  return core.request<AgentV2UsageSummary>(
    suffix ? `agents/v2/usage?${suffix}` : "agents/v2/usage",
  );
}

export function streamSideQuestionV2(
  core: Pick<AgentV2CoreClient, "stream">,
  threadId: string,
  input: { content: string; connectionRef?: string; model?: string },
  options: { signal?: AbortSignal; onEvent: (frame: SSEFrame) => void },
) {
  return core.stream(
    `agents/v2/threads/${encodeURIComponent(threadId)}/side`,
    input,
    options,
  );
}

export async function listAgentProfilesV2(
  core: AgentV2CoreClient,
): Promise<AgentProfileV2[]> {
  const res = await core.request<{ profiles: AgentProfileV2[] }>(
    "agents/v2/profiles",
  );
  return res.profiles ?? [];
}

export async function createAgentProfileV2(
  core: AgentV2CoreClient,
  input: AgentProfileV2Input,
): Promise<AgentProfileV2> {
  const res = await core.request<{ profile: AgentProfileV2 }>(
    "agents/v2/profiles",
    "POST",
    input,
  );
  return res.profile;
}

export async function updateAgentProfileV2(
  core: AgentV2CoreClient,
  profileId: string,
  input: AgentProfileV2Input,
): Promise<AgentProfileV2> {
  const res = await core.request<{ profile: AgentProfileV2 }>(
    `agents/v2/profiles/${encodeURIComponent(profileId)}`,
    "PATCH",
    input,
  );
  return res.profile;
}

export async function deleteAgentProfileV2(
  core: AgentV2CoreClient,
  profileId: string,
): Promise<void> {
  await core.request<{ deleted: boolean }>(
    `agents/v2/profiles/${encodeURIComponent(profileId)}`,
    "DELETE",
  );
}

export async function listAgentApprovals(
  core: Pick<AgentV2CoreClient, "request">,
  status = "pending",
  limit = 50,
): Promise<AgentApproval[]> {
  const qs = new URLSearchParams();
  if (status) qs.set("status", status);
  if (limit > 0) qs.set("limit", String(limit));
  const res = await core.request<{ approvals?: AgentApproval[] }>(
    `agents/v2/approvals?${qs.toString()}`,
  );
  return res.approvals ?? [];
}

export async function resolveAgentApproval(
  core: Pick<AgentV2CoreClient, "request">,
  approvalId: string,
  decision: "approve" | "reject",
  note = "",
): Promise<{ approval?: AgentApproval }> {
  return core.request<{ approval?: AgentApproval }>(
    `agents/v2/approvals/${encodeURIComponent(approvalId)}`,
    "POST",
    {
      decision,
      ...(note.trim() ? { note: note.trim() } : {}),
      resume: false,
    },
  );
}
