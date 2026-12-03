package core

import "github.com/fased-ai/fased-app/internal/update"

const StateSchema = 36

// Only newly claimed password-free Local identities require the newer format.
const LocalOwnerStateSchema = 37
const localOwnerFeature = "local-os-owner-v1"

func supportedCoreStateSchema(schema int) bool {
	return schema == StateSchema || schema == LocalOwnerStateSchema || schema == RemoteOwnerStateSchema
}

// UpdateContract advertises formats, not update authority.
func UpdateContract() update.Contract {
	return update.Contract{Lifecycle: update.CurrentLifecycle(), Version: 1, Component: "core", Protocol: 1,
		PeerProtocol: update.Range{Min: 1, Max: 1},
		Features:     []string{"account-registry-v1", "fixture-proposals-v1"},
		RequiresPeer: []string{"fixture-public-status-v1", "fixture-approval-receipts-v1", "fixture-update-intents-v1", "fixture-update-staging-v1", "fixture-update-preflight-v1", "fixture-install-controller-v1"},
		State:        []update.StateSupport{{Name: "core-db", Versions: update.Range{Min: StateSchema, Max: RemoteOwnerStateSchema}, Features: []string{remoteOwnerFeature, localOwnerFeature, "owner-sessions-v1", "setup-v1", "core-pause-v1", "agents-v2"}}}}
}

func ManagedUpdateContract() update.Contract {
	c := UpdateContract()
	c.PeerProtocol = update.Range{Min: 2, Max: 2}
	c.Features = append(c.Features, "managed-custody-updates-v2")
	c.RequiresPeer = []string{"managed-custody-updates-v2"}
	return c
}
