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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
)

// Records the questions asked, answering each with answer.
type prompts struct {
	asked  []deletionPrompt
	answer bool
	err    error
}

// Stands in for the terminal: hasTerminal says whether there's one to ask on.
func stubPrompts(t *testing.T, hasTerminal, answer bool) *prompts {
	t.Helper()
	origTerminal, origAsk := stdinIsTerminalFn, askToDeleteFn
	t.Cleanup(func() { stdinIsTerminalFn, askToDeleteFn = origTerminal, origAsk })

	recorded := &prompts{answer: answer}
	stdinIsTerminalFn = func() bool { return hasTerminal }
	askToDeleteFn = func(prompt deletionPrompt) (bool, error) {
		recorded.asked = append(recorded.asked, prompt)
		return recorded.answer, recorded.err
	}
	return recorded
}

func writeFiles(t *testing.T, names ...string) []string {
	t.Helper()
	dir := t.TempDir()
	paths := []string{}
	for _, name := range names {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte("apiVersion: v1\n"), 0o600))
		paths = append(paths, path)
	}
	return paths
}

func TestConfirmDeletion(t *testing.T) {
	// Mutates package seams — sequential only.
	prompt := deletionPrompt{title: "Delete cluster", description: "", question: "Delete cluster acme?", affirmative: "Yes"}

	tests := []struct {
		name        string
		yes         bool
		hasTerminal bool
		answer      bool
		askErr      error
		wantAgreed  bool
		wantReason  string
		wantAsked   bool
	}{
		{name: "--yes agrees without asking", yes: true, wantAgreed: true},
		{name: "asks on a terminal: yes", hasTerminal: true, answer: true, wantAgreed: true, wantAsked: true},
		{name: "asks on a terminal: no", hasTerminal: true, wantAsked: true},
		{
			name:       "without a terminal, nothing is deleted",
			wantReason: "there's no terminal to ask on, and --yes wasn't set",
		},
		{
			name:        "asking fails",
			hasTerminal: true,
			askErr:      errors.New("user aborted"),
			wantReason:  "couldn't ask: user aborted",
			wantAsked:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorded := stubPrompts(t, tc.hasTerminal, tc.answer)
			recorded.err = tc.askErr

			agreed, reason := confirmDeletion(context.Background(), tc.yes, prompt)
			assert.Equal(t, tc.wantAgreed, agreed)
			assert.Equal(t, tc.wantReason, reason)
			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
		})
	}
}

func TestOfferToDeleteFiles(t *testing.T) {
	// Mutates package seams — sequential only.
	t.Run("deletes the files that exist, once agreed", func(t *testing.T) {
		recorded := stubPrompts(t, true, true)
		paths := writeFiles(t, "host.yaml", "container.yaml")
		missing := filepath.Join(t.TempDir(), "k3d.config.yaml")

		notes := offerToDeleteFiles(context.Background(), false, "k3d is gone.", paths[0], missing, paths[1])

		assert.Empty(t, notes)
		for _, path := range paths {
			assert.NoFileExists(t, path)
		}
		require.Len(t, recorded.asked, 1)
		assert.Equal(t, "Delete these files?", recorded.asked[0].question)
		assert.Equal(t, "k3d is gone.\n\n  "+paths[0]+"\n  "+paths[1], recorded.asked[0].description)
	})

	t.Run("keeps them when declined, saying how to delete them", func(t *testing.T) {
		recorded := stubPrompts(t, true, false)
		paths := writeFiles(t, "main.yaml")

		notes := offerToDeleteFiles(context.Background(), false, "acme is deleted.", paths...)

		assert.Equal(t, []string{"Kept 1 file. To delete it:\n    rm " + paths[0]}, notes)
		assert.FileExists(t, paths[0])
		require.Len(t, recorded.asked, 1)
		assert.Equal(t, "Delete this file?", recorded.asked[0].question)
	})

	t.Run("keeps several, one rm per line", func(t *testing.T) {
		stubPrompts(t, true, false)
		paths := writeFiles(t, "host.yaml", "container.yaml")

		notes := offerToDeleteFiles(context.Background(), false, "k3d is gone.", paths...)

		assert.Equal(t, []string{"Kept 2 files. To delete them:\n    rm " + paths[0] + "\n    rm " + paths[1]}, notes)
	})

	t.Run("keeps them without a terminal, saying why", func(t *testing.T) {
		stubPrompts(t, false, true)
		paths := writeFiles(t, "main.yaml")

		notes := offerToDeleteFiles(context.Background(), false, "acme is deleted.", paths...)

		assert.Equal(t, []string{
			"Kept 1 file: there's no terminal to ask on, and --yes wasn't set. To delete it:\n    rm " + paths[0],
		}, notes)
		assert.FileExists(t, paths[0])
	})

	t.Run("doesn't ask when there's nothing to delete", func(t *testing.T) {
		recorded := stubPrompts(t, true, true)

		assert.Empty(t, offerToDeleteFiles(context.Background(), false, "", filepath.Join(t.TempDir(), "main.yaml")))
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

	calls := &k3dCalls{}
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
			want:      k3dKept("couldn't check whether it exists: cannot connect to the Docker daemon"),
		},
		{
			name: "isn't there",
			want: k3dDeletion{gone: true, deleted: false, hasClusters: false, kept: ""},
		},
		{
			name:     "still has a Cluster",
			exists:   true,
			clusters: []string{"capi-cluster/acme"},
			answer:   true,
			want: k3dDeletion{
				gone: false, deleted: false, hasClusters: true,
				kept: "it still has the Cluster API objects of capi-cluster/acme, and they'd go with it",
			},
		},
		{
			name:    "can't check that it manages no cluster",
			exists:  true,
			listErr: errors.New("connection refused"),
			answer:  true,
			want:    k3dKept("couldn't check that it manages no cluster: connection refused"),
		},
		{
			name:        "deleted once agreed",
			exists:      true,
			answer:      true,
			want:        k3dDeletion{gone: true, deleted: true, hasClusters: false, kept: ""},
			wantAsked:   true,
			wantDeleted: true,
		},
		{
			name:      "kept when declined",
			exists:    true,
			want:      k3dKept(""),
			wantAsked: true,
		},
		{
			name:        "deleting it fails",
			exists:      true,
			answer:      true,
			deleteErr:   errors.New("removing volume"),
			want:        k3dKept("deleting it failed: removing volume"),
			wantAsked:   true,
			wantDeleted: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			recorded := stubPrompts(t, true, tc.answer)
			calls := stubK3D(t, tc.exists, tc.existsErr, tc.clusters, tc.listErr, tc.deleteErr)

			got := deleteK3DIfAgreed(context.Background(), false, "mgmt-acme")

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

	recorded := stubPrompts(t, true, false)
	stubK3D(t, true, nil, nil, nil, nil)

	deleteK3DIfAgreed(context.Background(), false, "mgmt-acme")

	require.Len(t, recorded.asked, 1)
	assert.Equal(t, "For the local provider, k3d mgmt-acme is acme itself.", recorded.asked[0].description)
}

func TestKeptK3DNote(t *testing.T) {
	tests := []struct {
		name     string
		args     DeleteClusterArgs
		deletion k3dDeletion
		want     string
	}{
		{
			name:     "declined: delete management deletes it later",
			deletion: k3dKept(""),
			want:     "Kept k3d mgmt-acme. `kubeaid-cli cluster delete management` deletes it.",
		},
		{
			name:     "the flag carries over",
			args:     DeleteClusterArgs{ManagementClusterName: "mgmt-blue"},
			deletion: k3dKept("there's no terminal to ask on, and --yes wasn't set"),
			want: "Kept k3d mgmt-acme: there's no terminal to ask on, and --yes wasn't set. " +
				"`kubeaid-cli cluster delete management --management-cluster-name mgmt-blue` deletes it.",
		},
		{
			// delete management keeps such a k3d too.
			name: "still has a Cluster: no command to delete it",
			deletion: k3dDeletion{
				gone: false, deleted: false, hasClusters: true,
				kept: "it still has the Cluster API objects of capi-cluster/blue, and they'd go with it",
			},
			want: "Kept k3d mgmt-acme: it still has the Cluster API objects of capi-cluster/blue, and they'd go with it.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, keptK3DNote(tc.args, "mgmt-acme", tc.deletion))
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
		answer      bool
		wantNote    string
		wantAsked   bool
		wantDeleted bool
	}{
		{
			name:        "the main cluster answers",
			main:        sideActive,
			hasTerminal: true,
			answer:      true,
		},
		{
			name:        "the main cluster doesn't answer: asked on a terminal",
			main:        sideErr,
			hasTerminal: true,
			answer:      true,
			wantAsked:   true,
			wantDeleted: true,
		},
		{
			name:        "the main cluster doesn't answer: --yes doesn't delete it",
			main:        sideErr,
			yes:         true,
			hasTerminal: true,
			answer:      true,
			wantNote:    "the main cluster doesn't answer, which may only be a network problem",
		},
		{
			name:     "the main cluster doesn't answer: kept without a terminal",
			main:     sideErr,
			answer:   true,
			wantNote: "the main cluster doesn't answer, which may only be a network problem",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			recorded := stubPrompts(t, tc.hasTerminal, tc.answer)

			mainKubeconfig := writeFiles(t, "main.yaml")[0]
			origPath, origRead := constants.OutputPathMainClusterKubeconfig, readClusterSideFn
			t.Cleanup(func() { constants.OutputPathMainClusterKubeconfig, readClusterSideFn = origPath, origRead })
			constants.OutputPathMainClusterKubeconfig = mainKubeconfig
			readClusterSideFn = func(context.Context, string) kubernetes.ClusterSide { return tc.main }

			notes := offerToDeleteUnreachableMainKubeconfig(context.Background(), tc.yes)

			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
			if tc.wantAsked {
				assert.Contains(t, recorded.asked[0].description, "The main cluster doesn't answer: dial tcp 10.0.0.1:6443")
			}
			if tc.wantDeleted {
				assert.NoFileExists(t, mainKubeconfig)
			}
			if !tc.wantDeleted {
				assert.FileExists(t, mainKubeconfig)
			}
			if tc.wantNote == "" {
				assert.Empty(t, notes)
				return
			}
			require.Len(t, notes, 1)
			assert.Contains(t, notes[0], tc.wantNote)
			assert.Contains(t, notes[0], "rm "+mainKubeconfig)
		})
	}
}

func TestDeleteClusterStopsBeforeDeleting(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	tests := []struct {
		name         string
		provider     string
		args         DeleteClusterArgs
		pivot        kubernetes.Pivot
		hasTerminal  bool
		wantReport   string
		unwantReport string
		wantAsked    bool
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
			name:       "no terminal to ask on",
			provider:   constants.CloudProviderHetzner,
			pivot:      pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted),
			wantReport: "Didn't delete acme: there's no terminal to ask on, and --yes wasn't set. Nothing was deleted.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			messages := setUpPivotTest(t)
			recorded := stubPrompts(t, tc.hasTerminal, false)
			moves := stubMove(t, nil, nil)
			stubPivot(t, tc.pivot)

			origProvider := globals.CloudProviderName
			t.Cleanup(func() { globals.CloudProviderName = origProvider })
			globals.CloudProviderName = tc.provider

			report := runStopping(t, messages, func() { DeleteCluster(context.Background(), tc.args) })

			assert.Contains(t, report, tc.wantReport)
			if tc.unwantReport != "" {
				assert.NotContains(t, report, tc.unwantReport)
			}
			assert.Equal(t, tc.wantAsked, len(recorded.asked) == 1)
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

func TestDeleteManagementClusterKeepsK3DThatManagesACluster(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	messages := setUpPivotTest(t)
	recorded := stubPrompts(t, true, true)
	calls := stubK3D(t, true, nil, []string{"capi-cluster/acme"}, nil, nil)

	report := runStopping(t, messages, func() {
		DeleteManagementCluster(context.Background(), DeleteClusterArgs{ManagementClusterName: "", Yes: true})
	})

	assert.Equal(t, "Didn't delete k3d mgmt-acme: it still has the Cluster API objects of capi-cluster/acme, and they'd go with it. "+
		"Nothing was deleted.", report)
	assert.Empty(t, recorded.asked)
	assert.Empty(t, calls.deleted)
}

func TestDeleteManagementClusterWithoutK3DDoesNotSayItDeletedIt(t *testing.T) {
	// Mutates package seams, globals and os.Stdout — sequential only.
	setUpPivotTest(t)
	stubPrompts(t, false, false)
	calls := stubK3D(t, false, nil, nil, nil, nil)

	dir := t.TempDir()
	hostKubeconfig := writeFiles(t, "host.yaml")[0]
	origHost, origContainer := constants.OutputPathManagementClusterHostKubeconfig, constants.OutputPathManagementClusterContainerKubeconfig
	origK3DConfig, origMain := constants.OutputPathManagementClusterK3DConfig, constants.OutputPathMainClusterKubeconfig
	t.Cleanup(func() {
		constants.OutputPathManagementClusterHostKubeconfig = origHost
		constants.OutputPathManagementClusterContainerKubeconfig = origContainer
		constants.OutputPathManagementClusterK3DConfig, constants.OutputPathMainClusterKubeconfig = origK3DConfig, origMain
	})
	constants.OutputPathManagementClusterHostKubeconfig = hostKubeconfig
	constants.OutputPathManagementClusterContainerKubeconfig = filepath.Join(dir, "container.yaml")
	constants.OutputPathManagementClusterK3DConfig = filepath.Join(dir, "k3d.config.yaml")
	constants.OutputPathMainClusterKubeconfig = filepath.Join(dir, "main.yaml")

	out := captureStdout(t, func() {
		DeleteManagementCluster(context.Background(), DeleteClusterArgs{ManagementClusterName: "", Yes: false})
	})

	assert.Contains(t, out, "No k3d cluster mgmt-acme to delete")
	assert.Contains(t, out, "rm "+hostKubeconfig, "the kept kubeconfig is noted")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "rm "+hostKubeconfig) {
			assert.NotContains(t, line, "Kept", "the rm command gets its own line in the box")
		}
	}
	assert.NotContains(t, out, "Deleted k3d")
	assert.Empty(t, calls.deleted)
	assert.FileExists(t, hostKubeconfig, "kept without a terminal to ask on")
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
