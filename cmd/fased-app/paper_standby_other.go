//go:build !linux

package main

import (
	"context"
	"errors"
	"io"
)

func paperPrimary(string) error { return errors.New("independent Paper check requires Linux") }

// Other platforms retain the worker-only check.
func checkIndependentPaper(context.Context, string, string, string, io.Writer) error { return nil }
