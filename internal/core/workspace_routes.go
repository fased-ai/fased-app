package core

import (
	"net/http"
	"strings"
)

// The host checks the session before calling a workspace controller. Keep
// exact roots distinct from subtree-only routes, without redirects or cleaning.
type workspaceHandler func(*HTTPHandler, http.ResponseWriter, *http.Request, string)

func workspaceRoute(path string) workspaceHandler {
	rest, ok := strings.CutPrefix(path, "/api/v1/")
	if !ok {
		return nil
	}
	domain, tail, sub := strings.Cut(rest, "/")
	switch domain {
	case "mcp", "agents":
		if !sub {
			return nil
		}
		part, _, _ := strings.Cut(tail, "/")
		switch domain + "/" + part {
		case "mcp/clients":
			return (*HTTPHandler).mcpClientsAPI
		case "mcp/tokens":
			return (*HTTPHandler).mcpTokensAPI
		case "agents/v2":
			return (*HTTPHandler).agentsV2API
		}
	case "settings":
		if tail == "service-quotas" {
			return (*HTTPHandler).handleServiceQuotasAPI
		}
	case "data-plugins":
		return (*HTTPHandler).dataPluginsAPI
	case "wallets":
		return (*HTTPHandler).walletsAPI
	case "evm":
		return (*HTTPHandler).evmWalletsAPI
	case "tasks":
		return (*HTTPHandler).tasksAPI
	}
	if !sub {
		return nil
	}
	switch domain {
	case "market":
		return (*HTTPHandler).marketDataAPI
	case "intel":
		return (*HTTPHandler).worldIntelAPI
	case "predictions":
		return (*HTTPHandler).predictionsAPI
	case "automation":
		return (*HTTPHandler).automationAPI
	case "lab":
		return (*HTTPHandler).quantLabAPI
	case "desk":
		return (*HTTPHandler).deskAPI
	case "trade":
		return (*HTTPHandler).tradeAPI
	case "solana":
		return (*HTTPHandler).solanaTokensAPI
	case "system":
		return (*HTTPHandler).systemAdminAPI
	}
	return nil
}
