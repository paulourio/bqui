package main

import (
	"os"

	"github.com/paulourio/bqui/internal/appicon"
)

// writeAppIcon writes the packed app icon to path.
func writeAppIcon(path string) error {
	icns, err := appicon.ICNS()
	if err != nil {
		return err
	}

	return os.WriteFile(path, icns, filePerm)
}
