//go:build !linux

package custody

import (
	"context"
	"errors"
)

func VerifyLocalSignerProcess(context.Context, string) error {
	return errors.New("protected Local process verification requires Linux")
}
