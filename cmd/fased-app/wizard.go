package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/core"
)

func setupWizard(in *bufio.Reader, out io.Writer, settings *core.Setup) error {
	fmt.Fprintln(out, "Fased preferences. Installation and the active connection are managed separately.")
	for _, field := range []struct {
		label   string
		value   *string
		choices []string
	}{
		{"Saved deployment preference", &settings.Host, []string{"local", "vps"}},
		{"Wallet preference", &settings.WalletMode, []string{"skip", "watch", "external", "automation"}},
		{"AI preference", &settings.Provider, core.SetupProviders()},
	} {
		for {
			fmt.Fprintf(out, "%s (%s) [%s]: ", field.label, strings.Join(field.choices, "/"), *field.value)
			line, err := in.ReadString('\n')
			if err != nil {
				return errors.New("setup cancelled before saving")
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if slices.Contains(field.choices, line) {
				*field.value = line
				break
			}
			fmt.Fprintln(out, "Choose one of the listed values, or press Enter to keep the current value.")
		}
	}
	fmt.Fprintf(out, "Save %s / %s / %s? (yes/no): ", settings.Host, settings.WalletMode, settings.Provider)
	line, err := in.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "yes" {
		return errors.New("setup cancelled before saving")
	}
	settings.Step, settings.Complete = 3, true
	return settings.Validate()
}
