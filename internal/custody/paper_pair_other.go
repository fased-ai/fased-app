//go:build !linux

package custody

func claimPaperCore(string, string, uint64) (claim, error) { return nil, errPaperPair }
func claimPaperSigner(string, string) (paperPair, error)   { return nil, errPaperPair }
