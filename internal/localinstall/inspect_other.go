//go:build !linux

package localinstall

import "context"

func InspectService(ctx context.Context, paths Paths, _ bool) (State, error) {
	return Status(ctx, paths)
}
