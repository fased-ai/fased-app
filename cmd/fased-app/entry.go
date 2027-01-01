//go:build !fasedqa8 && !fased_paper_pair

package main

import "os"

func entry() error {
	return run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}
