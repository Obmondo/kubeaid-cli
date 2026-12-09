// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/huh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
)

// Records the questions asked, answering each with answer.
type prompts struct {
	asked     []deletionPrompt
	answer    bool
	err       error
	cancelled bool
}

// The operator's consent: --yes when yes, answering on a terminal when hasTerminal.
func testConsent(yes, hasTerminal, answer bool) (consent, *prompts) {
	recorded := &prompts{asked: nil, answer: answer, err: nil, cancelled: false}
	return consent{
		yes:      yes,
		terminal: hasTerminal,
		ask: func(prompt deletionPrompt) (bool, error) {
			recorded.asked = append(recorded.asked, prompt)
			return recorded.answer, recorded.err
		},
		cancel: func() { recorded.cancelled = true },
	}, recorded
}

func writeFiles(t *testing.T, names ...string) []string {
	t.Helper()
	dir := t.TempDir()
	paths := []string{}
	for _, name := range names {
		path := filepath.Join(dir, name)
		writeFile(t, path, "apiVersion: v1\n")
		paths = append(paths, path)
	}
	return paths
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// The files the delete commands look at.
type outputPaths struct {
	host, container, lan, k3dConfig, main string
}

// Points the output files at a temporary directory, without creating them.
func useTempOutputs(t *testing.T) outputPaths {
	t.Helper()
	origHost := constants.OutputPathManagementClusterHostKubeconfig
	origContainer := constants.OutputPathManagementClusterContainerKubeconfig
	origLAN := constants.OutputPathManagementClusterLANKubeconfig
	origK3DConfig, origMain := constants.OutputPathManagementClusterK3DConfig, constants.OutputPathMainClusterKubeconfig
	t.Cleanup(func() {
		constants.OutputPathManagementClusterHostKubeconfig = origHost
		constants.OutputPathManagementClusterContainerKubeconfig = origContainer
		constants.OutputPathManagementClusterLANKubeconfig = origLAN
		constants.OutputPathManagementClusterK3DConfig, constants.OutputPathMainClusterKubeconfig = origK3DConfig, origMain
	})

	dir := t.TempDir()
	paths := outputPaths{
		host:      filepath.Join(dir, "host.yaml"),
		container: filepath.Join(dir, "container.yaml"),
		lan:       filepath.Join(dir, "lan.yaml"),
		k3dConfig: filepath.Join(dir, "k3d.config.yaml"),
		main:      filepath.Join(dir, "main.yaml"),
	}
	constants.OutputPathManagementClusterHostKubeconfig = paths.host
	constants.OutputPathManagementClusterContainerKubeconfig = paths.container
	constants.OutputPathManagementClusterLANKubeconfig = paths.lan
	constants.OutputPathManagementClusterK3DConfig = paths.k3dConfig
	constants.OutputPathMainClusterKubeconfig = paths.main
	return paths
}

// Stands in for reading the main cluster: main, while its kubeconfig exists.
func stubMainSide(t *testing.T, main kubernetes.ClusterSide) {
	t.Helper()
	orig := readClusterSideFn
	t.Cleanup(func() { readClusterSideFn = orig })

	readClusterSideFn = func(_ context.Context, kubeconfigPath string) kubernetes.ClusterSide {
		if _, err := os.Stat(kubeconfigPath); err != nil {
			return sideMissing
		}
		return main
	}
}

func TestConsentConfirm(t *testing.T) {
	t.Parallel()
	prompt := deletionPrompt{title: "Delete cluster", description: "", question: "Delete cluster acme?", affirmative: "Yes"}

	tests := []struct {
		name          string
		yes           bool
		hasTerminal   bool
		answer        bool
		askErr        error
		wantAgreed    bool
		wantReason    string
		wantAsked     bool
		wantCancelled bool
	}{
		{name: "--yes agrees without asking", yes: true, hasTerminal: true, wantAgreed: true},
		{name: "--yes agrees without a terminal", yes: true, wantAgreed: true},
		{name: "asks on a terminal: yes", hasTerminal: true, answer: true, wantAgreed: true, wantAsked: true},
		{name: "asks on a terminal: no", hasTerminal: true, wantAsked: true},
		{
			name:       "without a terminal, nothing is deleted",
			wantReason: "there's no terminal to ask on, and --yes wasn't set",
		},
		{
			name:          "Ctrl+C cancels the run",
			hasTerminal:   true,
			askErr:        huh.ErrUserAborted,
			wantReason:    "cancelled",
			wantAsked:     true,
			wantCancelled: true,
		},
		{
			name:        "asking fails",
			hasTerminal: true,
			askErr:      errors.New("open /dev/tty: no such device or address"),
			wantReason:  "couldn't ask: open /dev/tty: no such device or address",
			wantAsked:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, recorded := testConsent(tc.yes, tc.hasTerminal, tc.answer)
			recorded.err = tc.askErr

			agreed, reason := c.confirm(context.Background(), prompt)

			assert.Equal(t, tc.wantAgreed, agreed)
			assert.Equal(t, tc.wantReason, reason)
			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
			assert.Equal(t, tc.wantCancelled, recorded.cancelled)
		})
	}
}

func TestOfferToDeleteFiles(t *testing.T) {
	t.Parallel()

	t.Run("deletes the files that exist, once agreed", func(t *testing.T) {
		t.Parallel()
		c, recorded := testConsent(false, true, true)
		paths := writeFiles(t, "host.yaml", "container.yaml")
		missing := filepath.Join(t.TempDir(), "k3d.config.yaml")

		notes := offerToDeleteFiles(context.Background(), c, "k3d is gone.", paths[0], missing, paths[1])

		assert.Empty(t, notes)
		for _, path := range paths {
			assert.NoFileExists(t, path)
		}
		require.Len(t, recorded.asked, 1)
		assert.Equal(t, "Delete these files?", recorded.asked[0].question)
		assert.Equal(t, "k3d is gone.\n\n  "+paths[0]+"\n  "+paths[1], recorded.asked[0].description)
	})

	t.Run("keeps them when declined, saying how to delete them", func(t *testing.T) {
		t.Parallel()
		c, recorded := testConsent(false, true, false)
		paths := writeFiles(t, "main.yaml")

		notes := offerToDeleteFiles(context.Background(), c, "acme is deleted.", paths...)

		assert.Equal(t, []string{"Kept 1 file. To delete it:\n    rm " + utils.ShellQuote(paths[0])}, notes)
		assert.FileExists(t, paths[0])
		require.Len(t, recorded.asked, 1)
		assert.Equal(t, "Delete this file?", recorded.asked[0].question)
	})

	t.Run("keeps several, one rm per line", func(t *testing.T) {
		t.Parallel()
		c, _ := testConsent(false, true, false)
		paths := writeFiles(t, "host.yaml", "container.yaml")

		notes := offerToDeleteFiles(context.Background(), c, "k3d is gone.", paths...)

		assert.Equal(t, []string{
			"Kept 2 files. To delete them:\n    rm " + utils.ShellQuote(paths[0]) + "\n    rm " + utils.ShellQuote(paths[1]),
		}, notes)
	})

	t.Run("quotes a path with a space", func(t *testing.T) {
		t.Parallel()
		c, _ := testConsent(false, true, false)
		dir := filepath.Join(t.TempDir(), "Application Support")
		require.NoError(t, os.Mkdir(dir, 0o700))
		path := filepath.Join(dir, "main.yaml")
		writeFile(t, path, "apiVersion: v1\n")

		notes := offerToDeleteFiles(context.Background(), c, "acme is deleted.", path)

		assert.Equal(t, []string{"Kept 1 file. To delete it:\n    rm '" + path + "'"}, notes)
	})

	t.Run("keeps them without a terminal, saying why", func(t *testing.T) {
		t.Parallel()
		c, _ := testConsent(false, false, true)
		paths := writeFiles(t, "main.yaml")

		notes := offerToDeleteFiles(context.Background(), c, "acme is deleted.", paths...)

		assert.Equal(t, []string{
			"Kept 1 file: there's no terminal to ask on, and --yes wasn't set. To delete it:\n    rm " + utils.ShellQuote(paths[0]),
		}, notes)
		assert.FileExists(t, paths[0])
	})

	t.Run("doesn't ask when there's nothing to delete", func(t *testing.T) {
		t.Parallel()
		c, recorded := testConsent(false, true, true)

		assert.Empty(t, offerToDeleteFiles(context.Background(), c, "", filepath.Join(t.TempDir(), "main.yaml")))
		assert.Empty(t, recorded.asked)
	})
}

// Records the k3d calls deleteK3DIfAgreed makes.
type k3dCalls struct {
	deleted string
}

func stubK3D(t *testing.T, exists bool, existsErr error, clusters []string, listErr, deleteErr error) *k3dCalls {
	t.Helper()
	origExists, origDelete, origList := k3dClusterExistsFn, deleteK3DClusterFn, listClustersFn
	t.Cleanup(func() { k3dClusterExistsFn, deleteK3DClusterFn, listClustersFn = origExists, origDelete, origList })

	calls := &k3dCalls{deleted: ""}
	k3dClusterExistsFn = func(context.Context, string) (bool, error) { return exists, existsErr }
	listClustersFn = func(context.Context, string) ([]string, error) { return clusters, listErr }
	deleteK3DClusterFn = func(_ context.Context, name string) error {
		calls.deleted = name
		return deleteErr
	}
	return calls
}

func TestDeleteK3DIfAgreed(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	tests := []struct {
		name        string
		exists      bool
		existsErr   error
		clusters    []string
		listErr     error
		deleteErr   error
		answer      bool
		want        k3dDeletion
		wantAsked   bool
		wantDeleted bool
	}{
		{
			name:      "can't check whether it exists",
			existsErr: errors.New("cannot connect to the Docker daemon"),
			want:      k3dDeletion{outcome: k3dKept, reason: "couldn't check whether it exists: cannot connect to the Docker daemon"},
		},
		{
			name: "isn't there",
			want: k3dDeletion{outcome: k3dAbsent, reason: ""},
		},
		{
			name:     "still has a Cluster",
			exists:   true,
			clusters: []string{"capi-cluster/acme"},
			answer:   true,
			want: k3dDeletion{
				outcome: k3dHasClusters,
				reason:  "it still has the Cluster API objects of capi-cluster/acme, and they'd go with it",
			},
		},
		{
			name:    "can't check that it manages no cluster",
			exists:  true,
			listErr: errors.New("connection refused"),
			answer:  true,
			want:    k3dDeletion{outcome: k3dKept, reason: "couldn't check that it manages no cluster: connection refused"},
		},
		{
			name:        "deleted once agreed",
			exists:      true,
			answer:      true,
			want:        k3dDeletion{outcome: k3dDeleted, reason: ""},
			wantAsked:   true,
			wantDeleted: true,
		},
		{
			name:      "kept when declined",
			exists:    true,
			want:      k3dDeletion{outcome: k3dKept, reason: ""},
			wantAsked: true,
		},
		{
			name:        "deleting it fails",
			exists:      true,
			answer:      true,
			deleteErr:   errors.New("Failed to delete 1 nodes: Try to delete them manually"),
			want:        k3dDeletion{outcome: k3dDeleteFailed, reason: "Failed to delete 1 nodes: Try to delete them manually"},
			wantAsked:   true,
			wantDeleted: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			c, recorded := testConsent(false, true, tc.answer)
			calls := stubK3D(t, tc.exists, tc.existsErr, tc.clusters, tc.listErr, tc.deleteErr)

			got := deleteK3DIfAgreed(context.Background(), c, "mgmt-acme")

			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
			if tc.wantAsked {
				assert.Equal(t, "Delete k3d mgmt-acme?", recorded.asked[0].question)
			}
			if tc.wantDeleted {
				assert.Equal(t, "mgmt-acme", calls.deleted)
				return
			}
			assert.Empty(t, calls.deleted)
		})
	}
}

func TestDeleteK3DIfAgreedSaysLocalK3DIsTheCluster(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	setUpPivotTest(t)
	origProvider := globals.CloudProviderName
	t.Cleanup(func() { globals.CloudProviderName = origProvider })
	globals.CloudProviderName = constants.CloudProviderLocal

	c, recorded := testConsent(false, true, false)
	stubK3D(t, true, nil, nil, nil, nil)

	deleteK3DIfAgreed(context.Background(), c, "mgmt-acme")

	require.Len(t, recorded.asked, 1)
	assert.Equal(t, "For the local provider, k3d mgmt-acme is acme itself.", recorded.asked[0].description)
}

func TestKeptK3DMessages(t *testing.T) {
	// Mutates globals — sequential only.
	setUpPivotTest(t)
	failed := "Deleting k3d mgmt-acme failed: Failed to delete 1 nodes: Try to delete them manually."
	partly := "Part of it may be deleted already: the log in " + constants.OutputLogsDirectory + " says what's left."

	tests := []struct {
		name       string
		k3dName    string
		deletion   k3dDeletion
		wantNote   string
		wantReport string
	}{
		{
			name:       "declined: delete management deletes it later",
			k3dName:    "mgmt-acme",
			deletion:   k3dDeletion{outcome: k3dKept, reason: ""},
			wantNote:   "Kept k3d mgmt-acme. `kubeaid-cli cluster delete management` deletes it.",
			wantReport: "Didn't delete k3d mgmt-acme. Nothing was deleted.",
		},
		{
			name:     "another k3d: the command names it",
			k3dName:  "mgmt-blue",
			deletion: k3dDeletion{outcome: k3dKept, reason: "there's no terminal to ask on, and --yes wasn't set"},
			wantNote: "Kept k3d mgmt-blue: there's no terminal to ask on, and --yes wasn't set. " +
				"`kubeaid-cli cluster delete management --management-cluster-name mgmt-blue` deletes it.",
			wantReport: "Didn't delete k3d mgmt-blue: there's no terminal to ask on, and --yes wasn't set. Nothing was deleted.",
		},
		{
			// delete management keeps such a k3d too.
			name:    "still has a Cluster: no command to delete it",
			k3dName: "mgmt-acme",
			deletion: k3dDeletion{
				outcome: k3dHasClusters,
				reason:  "it still has the Cluster API objects of capi-cluster/blue, and they'd go with it",
			},
			wantNote: "Kept k3d mgmt-acme: it still has the Cluster API objects of capi-cluster/blue, and they'd go with it.",
			wantReport: "Didn't delete k3d mgmt-acme: it still has the Cluster API objects of capi-cluster/blue, " +
				"and they'd go with it. Nothing was deleted.",
		},
		{
			name:       "deleting it failed partway",
			k3dName:    "mgmt-acme",
			deletion:   k3dDeletion{outcome: k3dDeleteFailed, reason: "Failed to delete 1 nodes: Try to delete them manually"},
			wantNote:   failed + "\n" + partly,
			wantReport: failed + "\n  " + partly,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantNote, keptK3DNote(tc.k3dName, tc.deletion))
			assert.Equal(t, tc.wantReport, keptK3DReport(tc.k3dName, tc.deletion))
		})
	}
}

func TestK3DNameToDelete(t *testing.T) {
	// Mutates package seams, globals and constants — sequential only.
	tests := []struct {
		name       string
		flag       string
		k3dConfig  string
		want       string
		wantReport []string
	}{
		{name: "nothing created: named after the cluster", want: "mgmt-acme"},
		{name: "nothing created: the flag", flag: "mgmt-blue", want: "mgmt-blue"},
		{name: "the k3d created for the cluster", k3dConfig: "metadata:\n  name: mgmt-blue\n", want: "mgmt-blue"},
		{
			name:      "the flag names the k3d created for the cluster",
			flag:      "mgmt-blue",
			k3dConfig: "metadata:\n  name: mgmt-blue\n",
			want:      "mgmt-blue",
		},
		{
			name:      "the flag names another k3d",
			flag:      "mgmt-blue",
			k3dConfig: "metadata:\n  name: mgmt-acme\n",
			wantReport: []string{
				"--management-cluster-name says k3d mgmt-blue, but acme was created with k3d mgmt-acme, " +
					"and its kubeconfigs point at that one. Run `" + testRerunCommand + "` without --management-cluster-name. " +
					"Nothing was deleted.",
			},
		},
		{
			name:      "can't tell which k3d was created",
			k3dConfig: "kind: Simple\n",
			wantReport: []string{
				"Can't tell which k3d cluster was created for acme: k3d config ",
				" has no metadata.name. Nothing was deleted.",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			messages := setUpPivotTest(t)
			paths := useTempOutputs(t)
			if tc.k3dConfig != "" {
				writeFile(t, paths.k3dConfig, tc.k3dConfig)
			}

			got := ""
			report := runStopping(t, messages, func() {
				got = k3dNameToDelete(context.Background(), DeleteClusterArgs{ManagementClusterName: tc.flag, Yes: false})
			})

			if len(tc.wantReport) == 0 {
				assert.Empty(t, report)
				assert.Equal(t, tc.want, got)
				return
			}
			for _, want := range tc.wantReport {
				assert.Contains(t, report, want)
			}
		})
	}
}

func TestOfferToDeleteK3DFiles(t *testing.T) {
	// Mutates package seams, globals and constants — sequential only.
	tests := []struct {
		name      string
		outcome   k3dOutcome
		main      kubernetes.ClusterSide
		noFiles   bool
		wantKept  string
		wantAsked bool
	}{
		{name: "no files", outcome: k3dAbsent, main: sideErr, noFiles: true},
		{name: "k3d deleted now: it had no Cluster", outcome: k3dDeleted, main: sideNoCluster, wantAsked: true},
		{name: "k3d was gone, and the main cluster has the Cluster", outcome: k3dAbsent, main: sideActive, wantAsked: true},
		{name: "k3d was gone, and the main cluster has it paused", outcome: k3dAbsent, main: sidePaused, wantAsked: true},
		{name: "k3d was gone, and there's no main cluster", outcome: k3dAbsent, main: sideMissing, wantAsked: true},
		{
			name:     "k3d was gone, and the main cluster doesn't answer",
			outcome:  k3dAbsent,
			main:     sideErr,
			wantKept: "kubeaid-cli can't tell whether the main cluster has the Cluster acme, so k3d may have had the only copy of its Cluster API objects.",
		},
		{
			name:     "k3d was gone, and the main cluster doesn't have the Cluster",
			outcome:  k3dAbsent,
			main:     sideNoCluster,
			wantKept: "the main cluster doesn't have the Cluster acme, so k3d had its Cluster API objects.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			paths := useTempOutputs(t)
			if !tc.noFiles {
				writeFile(t, paths.host, "apiVersion: v1\n")
				writeFile(t, paths.k3dConfig, "metadata:\n  name: mgmt-acme\n")
			}
			if !tc.main.Missing {
				writeFile(t, paths.main, "apiVersion: v1\n")
			}
			stubMainSide(t, tc.main)
			c, recorded := testConsent(false, true, true)

			notes := offerToDeleteK3DFiles(context.Background(), c, "mgmt-acme", k3dDeletion{outcome: tc.outcome, reason: ""})

			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
			if tc.wantKept != "" {
				assert.Equal(t, []string{
					"Kept the kubeconfigs and config of k3d mgmt-acme, which is gone:\n" + tc.wantKept +
						"\nWhile they're here, kubeaid-cli stops rather than create acme anew next to its machines:" +
						"\nsee " + moveRecoveryDoc + "#k3d-is-gone",
				}, notes)
				assert.FileExists(t, paths.host)
				assert.FileExists(t, paths.k3dConfig)
				return
			}

			assert.Empty(t, notes)
			assert.NoFileExists(t, paths.host)
			assert.NoFileExists(t, paths.k3dConfig)
			if tc.wantAsked {
				assert.Equal(t, "k3d mgmt-acme is gone, so its kubeconfigs and config aren't needed any more.\n\n  "+
					paths.host+"\n  "+paths.k3dConfig, recorded.asked[0].description)
			}
		})
	}
}

func TestOfferToDeleteUnreachableMainKubeconfig(t *testing.T) {
	// Mutates package seams, globals and constants — sequential only.
	tests := []struct {
		name        string
		main        kubernetes.ClusterSide
		yes         bool
		hasTerminal bool
		wantKept    bool
		wantAsked   bool
		wantDeleted bool
	}{
		{name: "the main cluster answers", main: sideActive, hasTerminal: true},
		{name: "the main cluster answers, with a Cluster API kubeaid-cli can't read", main: sideOtherVersion, hasTerminal: true},
		{
			name:        "the main cluster doesn't answer: asked on a terminal",
			main:        sideErr,
			hasTerminal: true,
			wantAsked:   true,
			wantDeleted: true,
		},
		{
			name:        "the main cluster doesn't answer: --yes doesn't delete it",
			main:        sideErr,
			yes:         true,
			hasTerminal: true,
			wantKept:    true,
		},
		{name: "the main cluster doesn't answer: kept without a terminal", main: sideErr, wantKept: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			paths := useTempOutputs(t)
			writeFile(t, paths.main, "apiVersion: v1\n")
			stubMainSide(t, tc.main)
			c, recorded := testConsent(tc.yes, tc.hasTerminal, true)

			notes := offerToDeleteUnreachableMainKubeconfig(context.Background(), c)

			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
			if tc.wantAsked {
				assert.Contains(t, recorded.asked[0].description, "The main cluster doesn't answer: dial tcp 10.0.0.1:6443")
			}
			if tc.wantDeleted {
				assert.NoFileExists(t, paths.main)
			}
			if !tc.wantDeleted {
				assert.FileExists(t, paths.main)
			}
			if !tc.wantKept {
				assert.Empty(t, notes)
				return
			}
			require.Len(t, notes, 1)
			assert.Contains(t, notes[0], "the main cluster doesn't answer, which may only be a network problem")
			assert.Contains(t, notes[0], "rm "+utils.ShellQuote(paths.main))
		})
	}
}

func TestDeleteClusterStopsBeforeDeleting(t *testing.T) {
	// Mutates package seams, globals and constants — sequential only.
	tests := []struct {
		name          string
		provider      string
		args          DeleteClusterArgs
		k3dConfig     string
		pivot         kubernetes.Pivot
		hasTerminal   bool
		askErr        error
		wantReport    string
		unwantReport  string
		wantAsked     bool
		wantCancelled bool
	}{
		{
			name:       "not a Cluster API cluster",
			provider:   constants.CloudProviderBareMetal,
			wantReport: "kubeaid-cli deletes only clusters it provisions with Cluster API, and acme is a bare-metal cluster.",
		},
		{
			name:       "a local cluster",
			provider:   constants.CloudProviderLocal,
			args:       DeleteClusterArgs{ManagementClusterName: "kind-acme", Yes: false},
			wantReport: "`kubeaid-cli cluster delete management --management-cluster-name kind-acme` deletes it.",
		},
		{
			name:       "--management-cluster-name names another k3d than the cluster's",
			provider:   constants.CloudProviderHetzner,
			args:       DeleteClusterArgs{ManagementClusterName: "mgmt-blue", Yes: false},
			k3dConfig:  "metadata:\n  name: mgmt-acme\n",
			pivot:      pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted),
			wantReport: "--management-cluster-name says k3d mgmt-blue, but acme was created with k3d mgmt-acme",
		},
		{
			name:       "nothing to delete",
			provider:   constants.CloudProviderHetzner,
			pivot:      pivotOf(sideNoCluster, sideMissing, kubernetes.PivotStateNotProvisioned),
			wantReport: "Neither k3d nor the main cluster has the Cluster acme, so Cluster API has nothing to delete.",
		},
		{
			name:         "pivoted, and k3d is gone",
			provider:     constants.CloudProviderHetzner,
			pivot:        pivotOf(sideMissing, sideActive, kubernetes.PivotStatePivoted),
			wantReport:   "If k3d is gone, create it with `kubeaid-cli devenv create`, then run `" + testRerunCommand + "` again",
			unwantReport: "docker start",
		},
		{
			name:     "pivoted, and k3d doesn't answer",
			provider: constants.CloudProviderHetzner,
			pivot:    pivotOf(sideErr, sideActive, kubernetes.PivotStatePivoted),
			wantReport: "docker start $(docker ps -aq --filter label=k3d.cluster=mgmt-acme)" +
				"\n  If k3d is gone, create it with `kubeaid-cli devenv create`",
		},
		{
			name:     "not pivoted, and k3d doesn't answer",
			provider: constants.CloudProviderHetzner,
			pivot:    pivotOf(sideErr, sideMissing, kubernetes.PivotStateNotPivoted),
			wantReport: "If k3d is only stopped, start it, then run `" + testRerunCommand + "` again:" +
				"\n    docker start $(docker ps -aq --filter label=k3d.cluster=mgmt-acme)" +
				"\n  If k3d was deleted, the Cluster API objects of acme went with it, and nothing manages its machines: see " +
				moveRecoveryDoc + "#k3d-is-gone",
			unwantReport: "devenv create",
		},
		{
			name:        "declined",
			provider:    constants.CloudProviderHetzner,
			pivot:       pivotOf(sideNoCluster, sideActive, kubernetes.PivotStatePivoted),
			hasTerminal: true,
			wantReport:  "Didn't delete acme. Nothing was deleted.",
			wantAsked:   true,
		},
		{
			name:          "Ctrl+C at the question",
			provider:      constants.CloudProviderHetzner,
			pivot:         pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted),
			hasTerminal:   true,
			askErr:        huh.ErrUserAborted,
			wantReport:    "Didn't delete acme: cancelled. Nothing was deleted.",
			wantAsked:     true,
			wantCancelled: true,
		},
		{
			name:       "no terminal to ask on",
			provider:   constants.CloudProviderHetzner,
			pivot:      pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted),
			wantReport: "Didn't delete acme: there's no terminal to ask on, and --yes wasn't set. Nothing was deleted.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			messages := setUpPivotTest(t)
			paths := useTempOutputs(t)
			if tc.k3dConfig != "" {
				writeFile(t, paths.k3dConfig, tc.k3dConfig)
			}
			c, recorded := testConsent(tc.args.Yes, tc.hasTerminal, false)
			recorded.err = tc.askErr
			moves := stubMove(t, nil, nil)
			stubPivot(t, tc.pivot)

			origProvider := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = origProvider })
			globals.CloudProviderName = tc.provider

			report := runStopping(t, messages, func() { deleteCluster(context.Background(), tc.args, c) })

			assert.Contains(t, report, tc.wantReport)
			if tc.unwantReport != "" {
				assert.NotContains(t, report, tc.unwantReport)
			}
			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
			assert.Equal(t, tc.wantCancelled, recorded.cancelled)
			assert.False(t, moves.moved, "nothing is moved before the operator agrees")
		})
	}
}

func TestDeleteClusterPromptSaysWhatHappens(t *testing.T) {
	// Mutates globals — sequential only.
	setUpPivotTest(t)
	origProvider := globals.CloudProviderName
	t.Cleanup(func() { globals.CloudProviderName = origProvider })
	globals.CloudProviderName = constants.CloudProviderHetzner

	notPivoted := deleteClusterPrompt(pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted), "mgmt-acme")
	assert.Equal(t, "Delete cluster acme?", notPivoted.question)
	assert.Equal(t, "Cluster : acme (hetzner)\n\n"+
		"Cluster API deletes its machines and the infrastructure it created for it. This can't be undone.",
		notPivoted.description)

	pivoted := deleteClusterPrompt(pivotOf(sideNoCluster, sideActive, kubernetes.PivotStatePivoted), "mgmt-acme")
	assert.Contains(t, pivoted.description, "Cluster API is first moved from acme back into k3d mgmt-acme, which then deletes it.")
}

func TestCleanUpK3DAfterDeletingTheMainCluster(t *testing.T) {
	// Mutates package seams, globals and constants — sequential only.
	t.Run("offers k3d's files without asking the main cluster, which is deleted", func(t *testing.T) {
		setUpPivotTest(t)
		paths := useTempOutputs(t)
		writeFile(t, paths.host, "apiVersion: v1\n")
		writeFile(t, paths.main, "apiVersion: v1\n")
		stubMainSide(t, sideErr)
		calls := stubK3D(t, true, nil, nil, nil, nil)
		c, recorded := testConsent(false, true, true)

		notes := cleanUpK3D(context.Background(), c, "mgmt-acme")

		assert.Empty(t, notes)
		assert.Equal(t, "mgmt-acme", calls.deleted)
		require.Len(t, recorded.asked, 2)
		assert.Equal(t, "Delete k3d mgmt-acme?", recorded.asked[0].question)
		assert.Equal(t, "Delete this file?", recorded.asked[1].question)
		assert.NoFileExists(t, paths.host)
	})

	t.Run("deletes the Local cluster's LAN kubeconfig too", func(t *testing.T) {
		setUpPivotTest(t)
		paths := useTempOutputs(t)
		writeFile(t, paths.lan, "apiVersion: v1\n")
		stubK3D(t, true, nil, nil, nil, nil)
		c, recorded := testConsent(false, true, true)

		notes := cleanUpK3D(context.Background(), c, "mgmt-acme")

		assert.Empty(t, notes)
		assert.Len(t, recorded.asked, 2)
		assert.NoFileExists(t, paths.lan)
	})

	t.Run("keeps them with k3d", func(t *testing.T) {
		setUpPivotTest(t)
		paths := useTempOutputs(t)
		writeFile(t, paths.host, "apiVersion: v1\n")
		calls := stubK3D(t, true, nil, nil, nil, nil)
		c, recorded := testConsent(false, true, false)

		notes := cleanUpK3D(context.Background(), c, "mgmt-acme")

		assert.Equal(t, []string{"Kept k3d mgmt-acme. `kubeaid-cli cluster delete management` deletes it."}, notes)
		assert.Empty(t, calls.deleted)
		assert.Len(t, recorded.asked, 1)
		assert.FileExists(t, paths.host)
	})
}

func TestDeleteManagementClusterKeepsK3DThatManagesACluster(t *testing.T) {
	// Mutates package seams, globals and constants — sequential only.
	messages := setUpPivotTest(t)
	useTempOutputs(t)
	c, recorded := testConsent(true, true, true)
	calls := stubK3D(t, true, nil, []string{"capi-cluster/acme"}, nil, nil)

	report := runStopping(t, messages, func() {
		deleteManagementCluster(context.Background(), DeleteClusterArgs{ManagementClusterName: "", Yes: true}, c)
	})

	assert.Equal(t, "Didn't delete k3d mgmt-acme: it still has the Cluster API objects of capi-cluster/acme, and they'd go with it. "+
		"Nothing was deleted.", report)
	assert.Empty(t, recorded.asked)
	assert.Empty(t, calls.deleted)
}

func TestDeleteManagementClusterWithoutK3DDoesNotSayItDeletedIt(t *testing.T) {
	// Mutates package seams, globals, constants and os.Stdout — sequential only.
	setUpPivotTest(t)
	paths := useTempOutputs(t)
	writeFile(t, paths.host, "apiVersion: v1\n")
	stubMainSide(t, sideActive)
	c, _ := testConsent(false, false, false)
	calls := stubK3D(t, false, nil, nil, nil, nil)

	out := captureStdout(t, func() {
		deleteManagementCluster(context.Background(), DeleteClusterArgs{ManagementClusterName: "", Yes: false}, c)
	})

	assert.Contains(t, out, "No k3d cluster mgmt-acme to delete")
	assert.Contains(t, out, "rm "+utils.ShellQuote(paths.host), "the kept kubeconfig is noted")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "rm "+utils.ShellQuote(paths.host)) {
			assert.NotContains(t, line, "Kept", "the rm command gets its own line in the box")
		}
	}
	assert.NotContains(t, out, "Deleted k3d")
	assert.Empty(t, calls.deleted)
	assert.FileExists(t, paths.host, "kept without a terminal to ask on")
}

func TestDeleteManagementClusterAsksAboutTheMainClusterFirst(t *testing.T) {
	// Mutates package seams, globals, constants and os.Stdout — sequential only.
	tests := []struct {
		name      string
		answer    bool
		wantAsked int
		wantOut   string
	}{
		{
			// Once its kubeconfig is deleted, k3d's files guard nothing.
			name:      "the main cluster is deleted: then k3d's files too",
			answer:    true,
			wantAsked: 2,
		},
		{
			name:      "the main cluster may only be unreachable: k3d's files are kept",
			wantAsked: 1,
			wantOut:   "kubeaid-cli can't tell whether the main cluster has the Cluster acme, so k3d may have had the only copy of its Cluster API objects.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			paths := useTempOutputs(t)
			writeFile(t, paths.host, "apiVersion: v1\n")
			writeFile(t, paths.main, "apiVersion: v1\n")
			stubMainSide(t, sideErr)
			stubK3D(t, false, nil, nil, nil, nil)
			c, recorded := testConsent(false, true, tc.answer)

			out := captureStdout(t, func() {
				deleteManagementCluster(context.Background(), DeleteClusterArgs{ManagementClusterName: "", Yes: false}, c)
			})

			require.Len(t, recorded.asked, tc.wantAsked)
			assert.Contains(t, recorded.asked[0].description, "The main cluster doesn't answer")
			if tc.wantOut == "" {
				assert.Contains(t, recorded.asked[1].description, "k3d mgmt-acme is gone")
				assert.NoFileExists(t, paths.main)
				assert.NoFileExists(t, paths.host)
				return
			}
			assert.Contains(t, out, tc.wantOut)
			assert.FileExists(t, paths.main)
			assert.FileExists(t, paths.host)
		})
	}
}

// Returns what fn printed to stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)

	orig := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = orig })

	printed := make(chan string)
	go func() {
		out, _ := io.ReadAll(r)
		printed <- string(out)
	}()

	fn()
	os.Stdout = orig
	require.NoError(t, w.Close())
	return <-printed
}
