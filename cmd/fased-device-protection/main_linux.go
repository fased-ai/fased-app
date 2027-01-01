// Dedicated native installer entry for existing service installations. Do
// not replace or auto-upgrade a running owner's desktop to present this action.
package main

import (
	"os"

	"github.com/fased-ai/fased-app/internal/localinstall"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--enable-device-protection" {
		if localinstall.DeviceProtection(true) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 1 || localinstall.CheckInstalledVersion(true) != nil {
		os.Exit(1)
	}
}
