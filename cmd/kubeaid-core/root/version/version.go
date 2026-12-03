// Copyright 2025 Obmondo
// SPDX-License-Identifier: Apache-2.0

package version

import (
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"
)

// These variables are set at build time via -ldflags.
// When not set (e.g. plain 'go build' / 'go run'), resolveBuildInfo fills them from the VCS
// build info Go embeds into the binary.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

var VersionCommand = &cobra.Command{
	Use: "version",

	Short: "Print the kubeaid-cli version",

	Run: func(cmd *cobra.Command, args []string) {
		fmt.Print(String())
	},
}

// String is what both `version` and --version print.
func String() string {
	version, commit, date := resolveBuildInfo()
	return fmt.Sprintf("version: %s\ncommit:  %s\nbuilt:   %s\n", version, commit, date)
}

// resolveBuildInfo fills in what -ldflags didn't set from the VCS build info
// Go embeds when building inside a git checkout. It doesn't change Version:
// a dev build must stay "dev", so bare-metal nodes don't try to download a
// kubeaid-storagectl release that doesn't exist (see storagectlVersion).
func resolveBuildInfo() (version, commit, date string) {
	version, commit, date = Version, Commit, Date

	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return version, commit, date
	}

	if (version == "dev") &&
		(len(buildInfo.Main.Version) > 0) && (buildInfo.Main.Version != "(devel)") {
		version = buildInfo.Main.Version
	}

	var revision, modified, vcsTime string
	for _, setting := range buildInfo.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value
		case "vcs.time":
			vcsTime = setting.Value
		}
	}

	if (commit == "unknown") && (len(revision) > 0) {
		commit = revision[:min(7, len(revision))]
		if modified == "true" {
			commit += "-dirty"
		}
	}

	if (date == "unknown") && (len(vcsTime) > 0) {
		date = vcsTime
	}

	return version, commit, date
}
