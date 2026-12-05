// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Obmondo/kubeaid-cli/pkg/config"
	"github.com/Obmondo/kubeaid-cli/pkg/constants"
	"github.com/Obmondo/kubeaid-cli/pkg/globals"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/kubernetes"
)

const testRerunCommand = "kubeaid-cli cluster bootstrap"

var (
	sideMissing   = kubernetes.ClusterSide{Missing: true}
	sideErr       = kubernetes.ClusterSide{Err: errors.New("dial tcp 10.0.0.1:6443: connect: connection refused")}
	sideNoCluster = kubernetes.ClusterSide{}
	sideActive    = kubernetes.ClusterSide{HasCluster: true}
	sidePaused    = kubernetes.ClusterSide{HasCluster: true, Paused: true}

	sideOtherVersion = kubernetes.ClusterSide{Err: kubernetes.ErrClusterAPIVersionNotServed}
)

// What stop panics with in tests, instead of exiting the test binary.
type stopped struct{}

// Records the error messages logged, which is where stop puts its report.
type errorRecorder struct{ messages *[]string }

func (h errorRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (h errorRecorder) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		*h.messages = append(*h.messages, r.Message)
	}
	return nil
}

func (h errorRecorder) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h errorRecorder) WithGroup(string) slog.Handler { return h }

// Sets up what the reports read: the cluster's name, the command, the object counts. stop panics
// instead of exiting: run code that may stop through runStopping.
func setUpPivotTest(t *testing.T) *[]string {
	t.Helper()

	messages := &[]string{}
	origLogger, origExit := slog.Default(), exitFn
	origConfig, origCommandPath := config.ParsedGeneralConfig, globals.CommandPath
	origCount := countMovableObjectsFn
	t.Cleanup(func() {
		slog.SetDefault(origLogger)
		exitFn = origExit
		config.ParsedGeneralConfig, globals.CommandPath = origConfig, origCommandPath
		countMovableObjectsFn = origCount
	})

	slog.SetDefault(slog.New(errorRecorder{messages: messages}))
	exitFn = func() { panic(stopped{}) }
	config.ParsedGeneralConfig = &config.GeneralConfig{Cluster: config.ClusterConfig{Name: "acme"}}
	globals.CommandPath = testRerunCommand
	countMovableObjectsFn = func(context.Context, string) (int, error) { return 7, nil }
	return messages
}

// Runs fn and returns the report it stopped with, or "" when it didn't stop.
func runStopping(t *testing.T, messages *[]string, fn func()) (report string) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		if _, ok := recovered.(stopped); !ok {
			panic(recovered)
		}
		require.NotEmpty(t, *messages, "stop logs its report")
		report = (*messages)[len(*messages)-1]
	}()

	fn()
	return ""
}

func stubPivot(t *testing.T, pivots ...kubernetes.Pivot) {
	t.Helper()
	orig := getPivotFn
	t.Cleanup(func() { getPivotFn = orig })

	calls := 0
	getPivotFn = func(context.Context) kubernetes.Pivot {
		pivot := pivots[min(calls, len(pivots)-1)]
		calls++
		return pivot
	}
}

func pivotOf(management, main kubernetes.ClusterSide, state kubernetes.PivotState) kubernetes.Pivot {
	return kubernetes.Pivot{Management: management, Main: main, State: state}
}

func patchCommand(kubeconfigPath string, paused string) string {
	return "kubectl --kubeconfig " + kubeconfigPath +
		" -n capi-cluster patch clusters.cluster.x-k8s.io acme --type merge -p '{\"spec\":{\"paused\":" + paused + "}}'"
}

func TestRequireSettledPivot(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	mainKubeconfig := constants.OutputPathMainClusterKubeconfig
	managementKubeconfig := constants.OutputPathManagementClusterHostKubeconfig

	tests := []struct {
		name         string
		pivot        kubernetes.Pivot
		wantReport   []string
		unwantReport []string
	}{
		{
			name:  "pivoted",
			pivot: pivotOf(sideNoCluster, sideActive, kubernetes.PivotStatePivoted),
		},
		{
			name:  "not pivoted",
			pivot: pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted),
		},
		{
			name:  "not provisioned",
			pivot: pivotOf(sideNoCluster, sideMissing, kubernetes.PivotStateNotProvisioned),
		},
		{
			name:  "a move into the main cluster didn't finish",
			pivot: pivotOf(sidePaused, sideNoCluster, kubernetes.PivotStateUnfinished),
			wantReport: []string{
				"acme is paused and nothing manages it: an earlier clusterctl move didn't finish, or someone paused it.",
				"k3d          : Cluster acme, paused, 7 Cluster API objects",
				"main cluster : no Cluster acme, 7 Cluster API objects",
				"Every object is in k3d. Unpause acme there, then run `" + testRerunCommand + "` again:",
				patchCommand(managementKubeconfig, "false"),
				"The failed run's log says where clusterctl stopped: " + constants.OutputLogsDirectory,
			},
		},
		{
			name:       "a move back into k3d didn't finish",
			pivot:      pivotOf(sideNoCluster, sidePaused, kubernetes.PivotStateUnfinished),
			wantReport: []string{"Every object is in the main cluster.", patchCommand(mainKubeconfig, "false")},
		},
		{
			name:         "both sides hold the Cluster",
			pivot:        pivotOf(sidePaused, sidePaused, kubernetes.PivotStateUnfinished),
			wantReport:   []string{"Either side may be missing objects", "won't pick a side", moveRecoveryDoc},
			unwantReport: []string{"kubectl"},
		},
		{
			name:         "the other side doesn't answer",
			pivot:        pivotOf(sideErr, sidePaused, kubernetes.PivotStateUnfinished),
			wantReport:   []string{"Don't unpause anything until you've checked both clusters"},
			unwantReport: []string{"kubectl"},
		},
		{
			name:  "both active",
			pivot: pivotOf(sideActive, sideActive, kubernetes.PivotStateBothActive),
			wantReport: []string{
				"acme is active in both k3d and the main cluster: two Cluster API instances manage the same machines.",
				"Pause both now",
				patchCommand(managementKubeconfig, "true"),
				patchCommand(mainKubeconfig, "true"),
				"Then unpause only the side that has every object: see " + moveRecoveryDoc,
			},
		},
		{
			name:  "can't tell: the main cluster doesn't answer",
			pivot: pivotOf(sideNoCluster, sideErr, kubernetes.PivotStateUnknown),
			wantReport: []string{
				"Can't tell whether acme was moved into the main cluster, so kubeaid-cli stops here.",
				"main cluster : doesn't answer: dial tcp 10.0.0.1:6443: connect: connection refused",
				"If acme is running, make it reachable (VPN, kubeconfig)",
				"If acme is really gone, remove its kubeconfig so that kubeaid-cli treats it as never created, " +
					"then run `" + testRerunCommand + "` again:\n    rm " + mainKubeconfig,
			},
			unwantReport: []string{"rm " + managementKubeconfig, "If k3d is only stopped", "If k3d was deleted"},
		},
		{
			// The main cluster answers without the Cluster, so k3d had the only copy: removing k3d's
			// kubeconfig would make bootstrap provision acme anew, next to its running machines.
			name:  "can't tell: k3d doesn't answer",
			pivot: pivotOf(sideErr, sideNoCluster, kubernetes.PivotStateUnknown),
			wantReport: []string{
				"k3d          : doesn't answer",
				"If k3d is only stopped, start it, then run `" + testRerunCommand + "` again: see " +
					moveRecoveryDoc + "#a-cluster-doesnt-answer",
				"If k3d was deleted, the Cluster API objects of acme went with it, and nothing manages its machines: see " +
					moveRecoveryDoc + "#k3d-is-gone",
			},
			unwantReport: []string{"rm ", "make it reachable"},
		},
		{
			// It answers, and may well have the Cluster: removing its kubeconfig would make bootstrap
			// provision acme anew.
			name:  "can't tell: the main cluster's Cluster API doesn't serve the version kubeaid-cli reads",
			pivot: pivotOf(sideNoCluster, sideOtherVersion, kubernetes.PivotStateUnknown),
			wantReport: []string{
				"main cluster : its Cluster API doesn't serve cluster.x-k8s.io/v1beta1, which this kubeaid-cli reads",
				"Upgrade kubeaid-cli to a release that reads the Cluster API version installed, then run `" +
					testRerunCommand + "` again.",
			},
			unwantReport: []string{"rm ", "make it reachable", "doesn't answer"},
		},
		{
			name:  "can't tell: neither answers",
			pivot: pivotOf(sideErr, sideErr, kubernetes.PivotStateUnknown),
			wantReport: []string{
				"If acme is running, make it reachable",
				"If k3d is only stopped",
				"rm " + mainKubeconfig,
				"If k3d was deleted: see " + moveRecoveryDoc + "#k3d-is-gone",
			},
			unwantReport: []string{"rm " + managementKubeconfig},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			messages := setUpPivotTest(t)
			stubPivot(t, tc.pivot)

			got := kubernetes.Pivot{}
			report := runStopping(t, messages, func() { got = requireSettledPivot(context.Background()) })
			if len(tc.wantReport) == 0 {
				assert.Empty(t, report)
				assert.Equal(t, tc.pivot, got)
				return
			}

			for _, want := range tc.wantReport {
				assert.Contains(t, report, want)
			}
			for _, unwant := range tc.unwantReport {
				assert.NotContains(t, report, unwant)
			}
		})
	}
}

func TestIsClusterPivoted(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	messages := setUpPivotTest(t)

	stubPivot(t, pivotOf(sideNoCluster, sideActive, kubernetes.PivotStatePivoted))
	assert.True(t, isClusterPivoted(context.Background()))

	stubPivot(t, pivotOf(sideActive, sideMissing, kubernetes.PivotStateNotPivoted))
	assert.False(t, isClusterPivoted(context.Background()))

	stubPivot(t, pivotOf(sideNoCluster, sideErr, kubernetes.PivotStateUnknown))
	assert.NotEmpty(t, runStopping(t, messages, func() { isClusterPivoted(context.Background()) }))
}

// Records the calls moveClusterAPIObjects makes.
type moveCalls struct {
	webhooksOf string
	from, to   string
	moved      bool
}

func stubMove(t *testing.T, webhooksErr, moveErr error) *moveCalls {
	t.Helper()
	origWait, origMove := waitForClusterAPIWebhooksFn, clusterctlMoveFn
	t.Cleanup(func() { waitForClusterAPIWebhooksFn, clusterctlMoveFn = origWait, origMove })

	calls := &moveCalls{}
	waitForClusterAPIWebhooksFn = func(_ context.Context, kubeconfigPath string, _ time.Duration) error {
		calls.webhooksOf = kubeconfigPath
		return webhooksErr
	}
	clusterctlMoveFn = func(_ context.Context, from, to string) error {
		calls.from, calls.to, calls.moved = from, to, true
		return moveErr
	}
	return calls
}

func TestMoveClusterAPIObjects(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	mainKubeconfig := constants.OutputPathMainClusterKubeconfig
	managementKubeconfig := constants.OutputPathManagementClusterHostKubeconfig
	errMove := errors.New(`error creating "cluster.x-k8s.io/v1beta2, Kind=Machine" capi-cluster/acme-control-plane-x7k2p: ` +
		`failed calling webhook "validation.machine.cluster.x-k8s.io"`)

	tests := []struct {
		name        string
		move        func() move
		webhooksErr error
		moveErr     error
		pivots      []kubernetes.Pivot
		wantFrom    string
		wantTo      string
		wantMoved   bool
		wantReport  []string
	}{
		{
			name:      "pivots",
			move:      pivotMove,
			pivots:    []kubernetes.Pivot{pivotOf(sideNoCluster, sideActive, kubernetes.PivotStatePivoted)},
			wantFrom:  managementKubeconfig,
			wantTo:    mainKubeconfig,
			wantMoved: true,
		},
		{
			name:      "moves back into k3d",
			move:      reversePivotMove,
			pivots:    []kubernetes.Pivot{pivotOf(sideActive, sideNoCluster, kubernetes.PivotStateNotPivoted)},
			wantFrom:  mainKubeconfig,
			wantTo:    managementKubeconfig,
			wantMoved: true,
		},
		{
			name:        "doesn't move while the target's webhooks don't answer",
			move:        pivotMove,
			webhooksErr: errors.New("after 10m0s, webhook validation.cluster.x-k8s.io has no CA bundle yet"),
			wantTo:      mainKubeconfig,
			wantReport: []string{
				"Didn't move acme into the main cluster: the Cluster API webhooks of the main cluster aren't answering, " +
					"so nothing was paused or moved.",
				"webhooks     : after 10m0s, webhook validation.cluster.x-k8s.io has no CA bundle yet",
			},
		},
		{
			name:      "reports a failed move, without retrying or unpausing",
			move:      pivotMove,
			moveErr:   errMove,
			pivots:    []kubernetes.Pivot{pivotOf(sidePaused, sideNoCluster, kubernetes.PivotStateUnfinished)},
			wantFrom:  managementKubeconfig,
			wantTo:    mainKubeconfig,
			wantMoved: true,
			wantReport: []string{
				"clusterctl move into the main cluster failed, and left acme paused.",
				"clusterctl   : " + errMove.Error(),
				"Every object is still in k3d.",
			},
		},
		{
			name:      "checks where Cluster API runs afterwards",
			move:      pivotMove,
			pivots:    []kubernetes.Pivot{pivotOf(sideNoCluster, sideNoCluster, kubernetes.PivotStateNotProvisioned)},
			wantFrom:  managementKubeconfig,
			wantTo:    mainKubeconfig,
			wantMoved: true,
			wantReport: []string{
				"clusterctl move into the main cluster reported success, but the main cluster doesn't manage acme.",
			},
		},
		{
			name:        "moving back, says the cluster wasn't deleted when k3d's webhooks don't answer",
			move:        reversePivotMove,
			webhooksErr: errors.New("after 10m0s, webhook default.cluster.cluster.x-k8s.io has no CA bundle yet"),
			wantTo:      managementKubeconfig,
			wantReport: []string{
				"Didn't move acme back into k3d: the Cluster API webhooks of k3d aren't answering, so nothing was paused or moved.",
				"\n  acme itself wasn't deleted.",
			},
		},
		{
			name:      "moving back, says the cluster wasn't deleted when the move doesn't take",
			move:      reversePivotMove,
			pivots:    []kubernetes.Pivot{pivotOf(sideNoCluster, sideActive, kubernetes.PivotStatePivoted)},
			wantFrom:  mainKubeconfig,
			wantTo:    managementKubeconfig,
			wantMoved: true,
			wantReport: []string{
				"clusterctl move back into k3d reported success, but k3d doesn't manage acme.",
				"\n  acme itself wasn't deleted.",
			},
		},
		{
			name:      "can't tell afterwards whether it was moved",
			move:      pivotMove,
			pivots:    []kubernetes.Pivot{pivotOf(sideNoCluster, sideErr, kubernetes.PivotStateUnknown)},
			wantFrom:  managementKubeconfig,
			wantTo:    mainKubeconfig,
			wantMoved: true,
			wantReport: []string{
				"Can't tell whether acme was moved into the main cluster, so kubeaid-cli stops here.",
			},
		},
		{
			name:      "moving back, can't tell afterwards whether it was moved: says which way, and that the cluster wasn't deleted",
			move:      reversePivotMove,
			pivots:    []kubernetes.Pivot{pivotOf(sideErr, sideNoCluster, kubernetes.PivotStateUnknown)},
			wantFrom:  mainKubeconfig,
			wantTo:    managementKubeconfig,
			wantMoved: true,
			wantReport: []string{
				"Can't tell whether acme was moved back into k3d, so kubeaid-cli stops here.",
				"\n  acme itself wasn't deleted.",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			messages := setUpPivotTest(t)
			calls := stubMove(t, tc.webhooksErr, tc.moveErr)
			if len(tc.pivots) > 0 {
				stubPivot(t, tc.pivots...)
			}

			report := runStopping(t, messages, func() { moveClusterAPIObjects(context.Background(), tc.move()) })

			assert.Equal(t, tc.wantTo, calls.webhooksOf, "waits for the target's webhooks")
			assert.Equal(t, tc.wantMoved, calls.moved)
			if tc.wantMoved {
				assert.Equal(t, tc.wantFrom, calls.from)
				assert.Equal(t, tc.wantTo, calls.to)
			}

			if len(tc.wantReport) == 0 {
				assert.Empty(t, report)
				return
			}
			for _, want := range tc.wantReport {
				assert.Contains(t, report, want)
			}
		})
	}
}

func TestMoveFailedReport(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	mainKubeconfig := constants.OutputPathMainClusterKubeconfig
	managementKubeconfig := constants.OutputPathManagementClusterHostKubeconfig

	tests := []struct {
		name         string
		move         func() move
		management   kubernetes.ClusterSide
		main         kubernetes.ClusterSide
		wantReport   []string
		unwantReport []string
	}{
		{
			name:       "before changing anything",
			move:       pivotMove,
			management: sideActive,
			main:       sideNoCluster,
			wantReport: []string{
				"clusterctl move into the main cluster failed before changing anything.",
				"Fix the cause, then run `" + testRerunCommand + "` again.",
			},
			unwantReport: []string{"kubectl"},
		},
		{
			name:       "every object still in the source",
			move:       pivotMove,
			management: sidePaused,
			main:       sideNoCluster,
			wantReport: []string{
				"acme keeps running, but while it's paused Cluster API won't repair, scale or upgrade it.",
				"Every object is still in k3d. Fix the cause, unpause acme there",
				patchCommand(managementKubeconfig, "false"),
			},
		},
		{
			name:         "partway",
			move:         pivotMove,
			management:   sidePaused,
			main:         sidePaused,
			wantReport:   []string{"clusterctl move into the main cluster failed partway.", "won't pick a side"},
			unwantReport: []string{"kubectl"},
		},
		{
			name:       "near its end",
			move:       pivotMove,
			management: sideNoCluster,
			main:       sidePaused,
			wantReport: []string{
				"clusterctl move into the main cluster failed near its end.",
				"Every object is in the main cluster. First remove what k3d still holds",
				"Then unpause acme in the main cluster, and run `" + testRerunCommand + "` again:",
				patchCommand(mainKubeconfig, "false"),
			},
		},
		{
			name:         "done despite the error",
			move:         pivotMove,
			management:   sideNoCluster,
			main:         sideActive,
			wantReport:   []string{"reported an error, but the main cluster now manages acme.", "again to carry on."},
			unwantReport: []string{"kubectl"},
		},
		{
			name:         "can't tell",
			move:         pivotMove,
			management:   sideErr,
			main:         sidePaused,
			wantReport:   []string{"can't tell where the Cluster API objects of acme are now", "k3d          : doesn't answer"},
			unwantReport: []string{"kubectl"},
		},
		{
			name:       "back into k3d, every object still in the main cluster",
			move:       reversePivotMove,
			management: sideNoCluster,
			main:       sidePaused,
			wantReport: []string{
				"clusterctl move back into k3d failed, and left acme paused.",
				"Every object is still in the main cluster.",
				patchCommand(mainKubeconfig, "false"),
				"acme itself wasn't deleted.",
			},
		},
		{
			name:         "back into k3d, near its end",
			move:         reversePivotMove,
			management:   sidePaused,
			main:         sideNoCluster,
			wantReport:   []string{"Every object is in k3d.", patchCommand(managementKubeconfig, "false")},
			unwantReport: []string{"remove what k3d still holds"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			stubPivot(t, pivotOf(tc.management, tc.main, kubernetes.PivotStateUnfinished))

			report := moveFailedReport(context.Background(), tc.move(), errors.New("error deleting\nerror reading"))

			assert.Contains(t, report, "clusterctl   : error deleting\n                 error reading")
			for _, want := range tc.wantReport {
				assert.Contains(t, report, want)
			}
			for _, unwant := range tc.unwantReport {
				assert.NotContains(t, report, unwant)
			}
		})
	}
}

func TestEveryObjectSteps(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	mainKubeconfig := constants.OutputPathMainClusterKubeconfig
	managementKubeconfig := constants.OutputPathManagementClusterHostKubeconfig
	removeStep := "First remove what k3d still holds: see " + moveRecoveryDoc + "#remove-what-k3d-still-holds"

	tests := []struct {
		name        string
		inMain      bool
		k3dObjects  int
		countErr    error
		wantSteps   []string
		unwantSteps []string
	}{
		{
			name:   "in k3d",
			inMain: false,
			wantSteps: []string{
				"Every object is in k3d. Unpause acme there, then run `" + testRerunCommand + "` again:",
				patchCommand(managementKubeconfig, "false"),
			},
			unwantSteps: []string{removeStep},
		},
		{
			name:       "in the main cluster, and k3d holds nothing",
			inMain:     true,
			k3dObjects: 0,
			wantSteps: []string{
				"Every object is in the main cluster. Unpause acme there, then run `" + testRerunCommand + "` again:",
				patchCommand(mainKubeconfig, "false"),
			},
			unwantSteps: []string{removeStep},
		},
		{
			name:       "in the main cluster, and k3d still holds objects",
			inMain:     true,
			k3dObjects: 2,
			wantSteps: []string{
				removeStep,
				"Then unpause acme in the main cluster, and run `" + testRerunCommand + "` again:",
				patchCommand(mainKubeconfig, "false"),
			},
		},
		{
			name:      "in the main cluster, and k3d's objects can't be counted",
			inMain:    true,
			countErr:  errors.New("connection refused"),
			wantSteps: []string{removeStep},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setUpPivotTest(t)
			countMovableObjectsFn = func(_ context.Context, kubeconfigPath string) (int, error) {
				assert.Equal(t, managementKubeconfig, kubeconfigPath, "counts what k3d holds")
				return tc.k3dObjects, tc.countErr
			}

			steps := everyObjectSteps(context.Background(), tc.inMain)

			for _, want := range tc.wantSteps {
				assert.Contains(t, steps, want)
			}
			for _, unwant := range tc.unwantSteps {
				assert.NotContains(t, steps, unwant)
			}
		})
	}
}

func TestDescribeSide(t *testing.T) {
	// Mutates package seams and globals — sequential only.
	setUpPivotTest(t)

	assert.Equal(t, "no kubeconfig at /acme/main.yaml", describeSide(context.Background(), sideMissing, "/acme/main.yaml"))
	assert.Equal(t, "doesn't answer: dial tcp 10.0.0.1:6443: connect: connection refused",
		describeSide(context.Background(), sideErr, "/acme/main.yaml"))
	assert.Equal(t, "Cluster acme, active, 7 Cluster API objects", describeSide(context.Background(), sideActive, "/acme/main.yaml"))

	countMovableObjectsFn = func(context.Context, string) (int, error) { return 0, errors.New("forbidden") }
	assert.Equal(t, "Cluster acme, paused", describeSide(context.Background(), sidePaused, "/acme/main.yaml"))
}

func TestShellQuote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "a plain path", in: "/home/acme/.config/kubeaid-cli/acme/kubeconfigs/main.yaml", want: "/home/acme/.config/kubeaid-cli/acme/kubeconfigs/main.yaml"},
		{name: "every safe character", in: "a@b%c+d=e:f,g.h/i_j-k", want: "a@b%c+d=e:f,g.h/i_j-k"},
		{
			name: "a space, as under macOS's Application Support",
			in:   "/Users/acme/Library/Application Support/kubeaid-cli/acme/kubeconfigs/main.yaml",
			want: "'/Users/acme/Library/Application Support/kubeaid-cli/acme/kubeconfigs/main.yaml'",
		},
		{name: "a single quote", in: "/home/acme's/main.yaml", want: `'/home/acme'\''s/main.yaml'`},
		{name: "shell expansion", in: "$HOME/main.yaml", want: "'$HOME/main.yaml'"},
		{name: "empty", in: "", want: "''"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, shellQuote(tc.in))
		})
	}
}

func TestPatchPausedCommandQuotesThePath(t *testing.T) {
	// Mutates globals — sequential only.
	setUpPivotTest(t)

	assert.Equal(t,
		"kubectl --kubeconfig '/Users/acme/Library/Application Support/kubeaid-cli/acme/kubeconfigs/main.yaml' "+
			`-n capi-cluster patch clusters.cluster.x-k8s.io acme --type merge -p '{"spec":{"paused":false}}'`,
		patchPausedCommand("/Users/acme/Library/Application Support/kubeaid-cli/acme/kubeconfigs/main.yaml", false),
	)
}
