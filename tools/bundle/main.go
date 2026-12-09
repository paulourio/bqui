// Command bundle assembles bqui.app from a darwin binary. It runs on any OS,
// so the app can be packaged on Linux and copied to a Mac.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/bundle"
)

func main() {
	bin := flag.String("bin", "", "path to the darwin bqui executable")
	out := flag.String("o", "dist/bqui.app", "output .app directory")
	notices := flag.String("notices", "THIRD_PARTY_NOTICES.md", "third-party notices copied into Contents/Resources ('' to skip)")
	icon := flag.String("icon", string(appicon.Default), "app icon variant (default or christmas)")
	info := bundle.DefaultInfo("0.0.0")
	flag.StringVar(&info.ID, "id", info.ID, "CFBundleIdentifier")
	flag.StringVar(&info.Version, "version", info.Version, "bundle version")
	flag.StringVar(&info.MinOS, "min-os", info.MinOS, "LSMinimumSystemVersion")
	zipOut := flag.String("zip", "", "also write the bundle as a release zip here")
	flag.Parse()

	if *bin == "" {
		fmt.Fprintln(os.Stderr, "bundle: -bin is required")
		os.Exit(2)
	}

	variant, err := appicon.ParseVariant(*icon)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bundle:", err)
		os.Exit(2)
	}

	info.Icon = variant

	if err := bundle.Build(*bin, *out, *notices, info); err != nil {
		fmt.Fprintln(os.Stderr, "bundle:", err)
		os.Exit(1)
	}

	if *zipOut != "" {
		if err := zipBundle(*out, *zipOut); err != nil {
			fmt.Fprintln(os.Stderr, "bundle:", err)
			os.Exit(1)
		}
	}
}
