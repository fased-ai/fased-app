//go:build !linux

package providers

import "context"

func googleBinding(string, AIConnectionView) string { return "" }
func googleTurn(context.Context, string, string, string, string, string, func() error) (Result, error) {
	return Result{}, errWorker
}
func discoverGoogleResearch(context.Context, string, string) researchCatalog {
	return researchCatalog{}
}

func EnrollGoogleTasks(context.Context, string, []AIConnectionView) error { return errWorker }
