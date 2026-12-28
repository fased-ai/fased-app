package core

import (
	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/providers"
)

// Public IPC contracts retain their wire types across the module boundary.
type (
	ServiceQuotaRule        = providers.ServiceQuotaRule
	ServiceQuotaDecision    = providers.ServiceQuotaDecision
	AgentV2SecretSubmission = agents.AgentV2SecretSubmission
	AgentStreamEvent        = agents.AgentStreamEvent
	AgentV2SideInput        = agents.AgentV2SideInput
	AgentV2SideResult       = agents.AgentV2SideResult
	AgentV2PromptInput      = agents.AgentV2PromptInput
	AgentV2RunResult        = agents.AgentV2RunResult
	AgentV2ApprovalResult   = agents.AgentV2ApprovalResult
	AgentProfile            = agents.AgentProfile
	AgentProfileInput       = agents.AgentProfileInput
	AIConnectionCommand     = providers.AIConnectionCommand
	AIConnectionView        = providers.AIConnectionView
	AITaskRequest           = providers.AITaskRequest
	AITaskResult            = providers.AITaskResult
	AgentApproval           = agents.AgentApproval
	AgentThread             = agents.AgentThread
	AgentThreadDetail       = agents.AgentThreadDetail
	AgentToolCall           = agents.AgentToolCall
	AgentToolSpec           = agents.AgentToolSpec
	AgentV2ImageAttachment  = agents.AgentV2ImageAttachment
	AgentV2Memory           = agents.AgentV2Memory
	AgentV2Message          = agents.AgentV2Message
	HostCLIStatus           = providers.HostCLIStatus
	MCPTokenView            = agents.MCPTokenView
	MemoryInput             = agents.MemoryInput
	MemoryUpdateInput       = agents.MemoryUpdateInput
	ModelManifestStatus     = providers.ModelManifestStatus
	ProviderModel           = providers.ProviderModel
	ProviderSignInView      = providers.ProviderSignInView
	TaskThreadLinks         = agents.TaskThreadLinks
)

type AgentV2UsageModelRow = agents.UsageModelRow
type AgentV2UsageSummary = agents.UsageSummary

// SetupProviders includes the setup-only opt-out. A preference never enables an account.
func SetupProviders() []string {
	return append([]string{"none"}, providers.CanonicalProviderOrder...)
}
