//go:build !linux

package custody

func claimPaperCore(string, string) (claim, error)       { return nil, errPaperPair }
func claimPaperSigner(string, string) (paperPair, error) { return nil, errPaperPair }
