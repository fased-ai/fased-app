//go:build !linux

package custody

import "context"

func claimPaperCore(context.Context, string, string, uint64) (claim, error) { return nil, errPaperPair }
func claimPaperSigner(string, string) (paperPair, error)                    { return nil, errPaperPair }
