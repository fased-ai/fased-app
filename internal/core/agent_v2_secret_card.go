package core

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/fased-ai/fased-app/internal/agents"
)

func previewRequestSecret(ctx context.Context, s *Store, _ string, raw json.RawMessage) (agents.Draft, error) {
	return s.AI.PreviewSecret(ctx, raw)
}

func executeRequestSecretMissingInput(_ context.Context, _ *Store, _ string, _ json.RawMessage) (any, error) {
	return nil, errors.New("request_secret requires an encrypted owner secret submission via the secret-card approval dialog")
}
