package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultAPIBaseURL = "https://api.fased.ai"
	DefaultRPCBaseURL = "https://rpc.fased.ai"

	RegionUSEast      = "us-east"
	RegionEUCentral   = "eu-central"
	RegionAPNortheast = "ap-northeast"

	MEVModeStandard     = "standard"
	MEVModeJitoTurbo    = "jito_turbo"
	MEVModeHeliusSender = "helius_sender"
)

// ServiceConfig controls optional Fased Cloud managed services (Cloud Runner, Fast-Lane RPC,
// Curated News Stream, Hosted MCP API) without ever exporting local custody keys.
type ServiceConfig struct {
	APIBaseURL         string `json:"apiBaseUrl"`
	RPCBaseURL         string `json:"rpcBaseUrl"`
	CloudRunnerEnabled bool   `json:"cloudRunnerEnabled"`
	ManagedRPCEnabled  bool   `json:"managedRpcEnabled"`
	ManagedNewsEnabled bool   `json:"managedNewsEnabled"`
	HostedMCPEnabled   bool   `json:"hostedMcpEnabled"`
	MEVRelayMode       string `json:"mevRelayMode"`
	CloudRunnerRegion  string `json:"cloudRunnerRegion"`
	UpdatedAt          int64  `json:"updatedAt,omitempty"`
}

// DefaultServiceConfig returns the safe local-first default (all cloud relays OFF until opted in).
func DefaultServiceConfig() ServiceConfig {
	return ServiceConfig{
		APIBaseURL:         DefaultAPIBaseURL,
		RPCBaseURL:         DefaultRPCBaseURL,
		CloudRunnerEnabled: false,
		ManagedRPCEnabled:  false,
		ManagedNewsEnabled: false,
		HostedMCPEnabled:   false,
		MEVRelayMode:       MEVModeStandard,
		CloudRunnerRegion:  RegionUSEast,
	}
}

// RunnerTaskSnapshot is the strictly zero-secret, non-custodial task projection synced to Cloud Runner.
// Wallet private keys, API secrets, and passphrases are NEVER included.
type RunnerTaskSnapshot struct {
	TaskID         string `json:"taskId"`
	Name           string `json:"name"`
	GoalDomain     string `json:"goalDomain"`
	ScheduleKind   string `json:"scheduleKind"`
	IntervalSec    int64  `json:"intervalSec,omitempty"`
	CronExpr       string `json:"cronExpr,omitempty"`
	ExecMode       string `json:"execMode"`
	ApprovalPolicy string `json:"approvalPolicy"`
	Venue          string `json:"venue,omitempty"`
	Symbol         string `json:"symbol,omitempty"`
	Cluster        string `json:"cluster,omitempty"`
	PolicyHash     string `json:"policyHash"`
	ActiveRevision int    `json:"activeRevision"`
	GraphNodes     int    `json:"graphNodes"`
	GraphEdges     int    `json:"graphEdges"`
	UpdatedAt      int64  `json:"updatedAt"`
}

// RunnerSyncReceipt records the latest sanitized Cloud Runner sync state.
type RunnerSyncReceipt struct {
	SyncedAt        int64                `json:"syncedAt"`
	Region          string               `json:"region"`
	Endpoint        string               `json:"endpoint"`
	Mode            string               `json:"mode"` // local_staged | remote_synced
	TaskCount       int                  `json:"taskCount"`
	ZeroSecretsOnly bool                 `json:"zeroSecretsOnly"`
	RemoteStatus    string               `json:"remoteStatus,omitempty"`
	Tasks           []RunnerTaskSnapshot `json:"tasks"`
}

// ValidateCloudURL enforces HTTPS on public hosts and rejects private/link-local/metadata IPs
// to prevent SSRF. Loopback HTTP is permitted only when allowLoopbackForTest is explicitly true.
func ValidateCloudURL(raw string, allowLoopbackForTest bool) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("cloud endpoint URL required")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", errors.New("invalid cloud endpoint URL")
	}
	if u.User != nil {
		return "", errors.New("credentials in cloud endpoint URL are forbidden")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "", errors.New("cloud endpoint host required")
	}
	if allowLoopbackForTest && (host == "127.0.0.1" || host == "localhost" || host == "::1") && (u.Scheme == "http" || u.Scheme == "https") {
		return trimmed, nil
	}
	if u.Scheme != "https" {
		return "", errors.New("cloud endpoint URL must use https://")
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", errors.New("cloud endpoint must not target local/internal hostnames")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return "", errors.New("cloud endpoint must not target private or loopback IP ranges")
		}
	}
	return trimmed, nil
}

// NormalizeServiceConfig validates and canonicalizes a ServiceConfig.
func NormalizeServiceConfig(in ServiceConfig, allowLoopbackForTest bool) (ServiceConfig, error) {
	out := DefaultServiceConfig()
	apiURL := strings.TrimSpace(in.APIBaseURL)
	if apiURL == "" {
		apiURL = DefaultAPIBaseURL
	}
	cleanAPI, err := ValidateCloudURL(apiURL, allowLoopbackForTest)
	if err != nil {
		return ServiceConfig{}, fmt.Errorf("apiBaseUrl: %w", err)
	}
	rpcURL := strings.TrimSpace(in.RPCBaseURL)
	if rpcURL == "" {
		rpcURL = DefaultRPCBaseURL
	}
	cleanRPC, err := ValidateCloudURL(rpcURL, allowLoopbackForTest)
	if err != nil {
		return ServiceConfig{}, fmt.Errorf("rpcBaseUrl: %w", err)
	}
	out.APIBaseURL = cleanAPI
	out.RPCBaseURL = cleanRPC
	out.CloudRunnerEnabled = in.CloudRunnerEnabled
	out.ManagedRPCEnabled = in.ManagedRPCEnabled
	out.ManagedNewsEnabled = in.ManagedNewsEnabled
	out.HostedMCPEnabled = in.HostedMCPEnabled
	switch strings.ToLower(strings.TrimSpace(in.MEVRelayMode)) {
	case MEVModeJitoTurbo:
		out.MEVRelayMode = MEVModeJitoTurbo
	case MEVModeHeliusSender:
		out.MEVRelayMode = MEVModeHeliusSender
	default:
		out.MEVRelayMode = MEVModeStandard
	}
	switch strings.ToLower(strings.TrimSpace(in.CloudRunnerRegion)) {
	case RegionEUCentral:
		out.CloudRunnerRegion = RegionEUCentral
	case RegionAPNortheast:
		out.CloudRunnerRegion = RegionAPNortheast
	default:
		out.CloudRunnerRegion = RegionUSEast
	}
	return out, nil
}

// PushRunnerSync sends a strictly non-custodial task snapshot bundle to a Cloud Runner relay endpoint.
func PushRunnerSync(ctx context.Context, client *http.Client, endpointURL string, entitlementTokenID string, region string, tasks []RunnerTaskSnapshot) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	body, err := json.Marshal(map[string]any{
		"entitlementTokenId": entitlementTokenID,
		"region":             region,
		"zeroSecretsOnly":    true,
		"tasks":              tasks,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpointURL, "/")+"/v1/runner/sync", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "fased-app/cloud-runner")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("cloud runner relay HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return fmt.Sprintf("HTTP %d", resp.StatusCode), nil
}
