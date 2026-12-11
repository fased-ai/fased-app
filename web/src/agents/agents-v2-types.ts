export type AgentThread = {
  id: string;
  profileId: string;
  title: string;
  connectionRef?: string;
  model?: string;
  summary?: string;
  sourceKind?: string;
  sourceRef?: string;
  taintedAt?: number;
  archived: boolean;
  createdAt: number;
  updatedAt: number;
  messageCount?: number;
  pendingApprovals?: number;
};

export type TaskThreadLinks = {
  byTask: Record<string, string>;
  byRun: Record<string, string>;
};

export type AgentToolCall = {
  id: string;
  threadId: string;
  messageId: string;
  callId: string;
  toolName: string;
  tier: "read" | "action" | string;
  argsJson: string;
  status:
    | "pending"
    | "awaiting_approval"
    | "running"
    | "completed"
    | "rejected"
    | "error"
    | string;
  resultJson?: string;
  errorText?: string;
  createdAt: number;
  completedAt?: number;
};

export type AgentApproval = {
  id: string;
  threadId: string;
  messageId: string;
  toolCallId: string;
  toolName: string;
  title: string;
  summary: string;
  payloadJson: string;
  status: "pending" | "approved" | "rejected" | "expired" | string;
  tainted?: boolean;
  decisionNote?: string;
  createdAt: number;
  decidedAt?: number;
};

export type AgentV2ImageAttachment = {
  mediaType: string;
  data: string;
  label?: string;
};

export type AgentV2Message = {
  id: string;
  threadId: string;
  seq: number;
  role: "user" | "assistant" | "system" | "tool" | string;
  content: string;
  reasoning?: string;
  status: string;
  model?: string;
  provider?: string;
  callId?: string;
  toolName?: string;
  inputTokens?: number;
  outputTokens?: number;
  cachedTokens?: number;
  errorText?: string;
  createdAt: number;
  toolCalls?: AgentToolCall[];
  approvals?: AgentApproval[];
};

export type AgentV2Memory = {
  id: string;
  profileId?: string;
  scope: string;
  title?: string;
  content: string;
  tags?: string;
  pinned: boolean;
  source: string;
  createdAt: number;
  updatedAt: number;
};

export type AgentThreadDetail = {
  thread: AgentThread;
  messages: AgentV2Message[];
  pendingApprovals: AgentApproval[];
};

export type AgentCompactResult = {
  thread: AgentThread;
  compacted: boolean;
  compactedMessages: number;
  remainingMessages: number;
  summaryChars: number;
};

export type AgentV2SideResult = {
  threadId: string;
  provider: string;
  model: string;
  content: string;
  reasoning?: string;
  inputTokens?: number;
  outputTokens?: number;
  cachedTokens?: number;
};

export type AgentV2UsageModelRow = {
  provider: string;
  model: string;
  turns: number;
  inputTokens: number;
  cachedTokens: number;
  outputTokens: number;
  totalTokens: number;
  estimatedCostMicroUsd: number;
  costKnown: boolean;
};

export type AgentV2UsageSummary = {
  profileId?: string;
  days: number;
  since?: number;
  turns: number;
  inputTokens: number;
  cachedTokens: number;
  outputTokens: number;
  totalTokens: number;
  estimatedCostMicroUsd: number;
  costKnown: boolean;
  unpricedTurns?: number;
  models: AgentV2UsageModelRow[];
};

export type AgentStreamEvent = {
  type: string;
  threadId?: string;
  messageId?: string;
  provider?: string;
  model?: string;
  handoffFromProvider?: string;
  handoffFromModel?: string;
  delta?: string;
  toolCall?: AgentToolCall;
  approval?: AgentApproval;
  message?: AgentV2Message;
  sideResult?: AgentV2SideResult;
  awaitingApproval?: boolean;
  recalledMemories?: number;
  recalledMemoryTitles?: string[];
  error?: string;
};

export type ChatSlashCommand =
  | { kind: "compact" }
  | { kind: "side"; question: string }
  | { kind: "message"; content: string };

import type { SSEFrame } from "../lib/sse";
export type { SSEFrame };

export type ParsedTaskDraft = {
  id: string;
  name: string;
  description: string;
  intervalSeconds: number;
  createdAt: number;
};

export type ApprovalField = { label: string; value: string };

export type InlineSegment =
  | { kind: "text"; text: string }
  | { kind: "bold"; text: string }
  | { kind: "code"; text: string }
  | { kind: "link"; text: string; url: string };

export type MessageCitation = {
  title: string;
  url: string;
  domain: string;
};

export type MarkdownBlock =
  | { kind: "code"; lang: string; code: string }
  | { kind: "list"; items: InlineSegment[][] }
  | { kind: "paragraph"; segments: InlineSegment[] };

export type AgentV2CoreClient = {
  mode: string;
  instanceId: string;
  request: <T>(
    route: string,
    method?: string,
    body?: unknown,
    signal?: AbortSignal,
    extraHeaders?: Record<string, string>,
  ) => Promise<T>;
  stream: (
    route: string,
    body: unknown,
    options: {
      signal?: AbortSignal;
      onEvent: (frame: SSEFrame) => void;
    },
  ) => Promise<void>;
};

export type AgentV2SecretSubmission = {
  value: string;
  passphrase?: string;
  name?: string;
};

export type ModelManifestEntry = {
  provider: string;
  id: string;
  name?: string;
  contextTokens?: number;
  outputTokens?: number;
  input?: number;
  cached?: number;
  output?: number;
  currency?: string;
  reasoning?: string;
  capabilities?: string[];
};

export type ModelManifestStatus = {
  loaded: boolean;
  source?: string;
  updatedAt?: number;
  sha256?: string;
  modelCount: number;
  models?: ModelManifestEntry[];
};

export type MCPDiscovery = {
  name: string;
  version: string;
  protocolVersion: string;
  scopes: string[];
  endpoint: string;
  toolCount: number;
  resourceCount: number;
};

export type StreamDraft = {
  messageId: string;
  provider?: string;
  model?: string;
  content: string;
  reasoning: string;
  toolCalls: AgentToolCall[];
  approvals: AgentApproval[];
  recalledMemories?: number;
  recalledMemoryTitles?: string[];
};

export type RecalledMemoriesInfo = {
  threadId: string;
  count: number;
  titles: string[];
};

export type HandoffInfo = {
  threadId: string;
  fromProvider: string;
  fromModel: string;
};

export type SideChatDraft = {
  threadId: string;
  question: string;
  content: string;
  reasoning: string;
  provider?: string;
  model?: string;
  loading: boolean;
  error?: string;
};

export type AgentProfileV2 = {
  id: string;
  name: string;
  persona: string;
  provider: string;
  model: string;
  connectionRef?: string;
  historyDays?: number;
};

export type AgentProfileV2Input = {
  name: string;
  persona?: string;
  provider?: string;
  model?: string;
  connectionRef?: string;
  historyDays?: number;
};
