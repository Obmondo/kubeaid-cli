// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package git

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/kubeaid-cli/pkg/utils/forge"
	"github.com/Obmondo/kubeaid-cli/pkg/utils/ui"
)

// fakePRForge stands in for gh, glab or tea.
type fakePRForge struct {
	openErr   error
	mergeHere bool
	mergeErr  error
	// states is what PRState answers, in order, then the last one again.
	states []forge.PRState

	opened, merges, stateCalls int
	asked                      bool
	title, body                string
}

func (f *fakePRForge) CLI() string       { return "gh" }
func (f *fakePRForge) ForgeName() string { return "GitHub" }
func (f *fakePRForge) PRWord() string    { return "pull request" }

func (f *fakePRForge) OpenPR(_ context.Context, _, _, title, body string) (*forge.PR, error) {
	f.opened++
	f.title, f.body = title, body
	if f.openErr != nil {
		return nil, f.openErr
	}
	return &forge.PR{Number: 7, URL: "https://github.com/acme/cfg/pull/7"}, nil
}

func (f *fakePRForge) MergePR(context.Context, *forge.PR) error {
	f.merges++
	return f.mergeErr
}

func (f *fakePRForge) PRState(context.Context, *forge.PR) (forge.PRState, error) {
	state := f.states[min(f.stateCalls, len(f.states)-1)]
	f.stateCalls++
	return state, nil
}

func (f *fakePRForge) install(t *testing.T) {
	t.Helper()
	origAsk, origInterval := askMergeHere, mergePollInterval
	t.Cleanup(func() { askMergeHere, mergePollInterval = origAsk, origInterval })
	mergePollInterval = time.Millisecond
	askMergeHere = func(prForge, *forge.PR) (bool, error) {
		f.asked = true
		return f.mergeHere, nil
	}
}

func TestWaitForPRWithForgeCLI(t *testing.T) {
	testCases := []struct {
		name           string
		fake           fakePRForge
		wantHandled    bool
		wantMerges     int
		wantStateCalls int
	}{
		{
			name:        "merged here",
			fake:        fakePRForge{mergeHere: true, states: []forge.PRState{forge.PROpen}},
			wantHandled: true,
			wantMerges:  1,
		},
		{
			name:           "merged on the forge, noticed by polling",
			fake:           fakePRForge{states: []forge.PRState{forge.PROpen, forge.PROpen, forge.PRMerged}},
			wantHandled:    true,
			wantStateCalls: 3,
		},
		{
			name: "merge refused here, then merged on the forge",
			fake: fakePRForge{
				mergeHere: true, mergeErr: errors.New("Pull Request is not mergeable"),
				states: []forge.PRState{forge.PROpen, forge.PRMerged},
			},
			wantHandled:    true,
			wantMerges:     1,
			wantStateCalls: 2,
		},
		{
			name:        "can't open the PR: falls back to the link",
			fake:        fakePRForge{openErr: errors.New("HTTP 403"), states: []forge.PRState{forge.PROpen}},
			wantHandled: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fake := tc.fake
			fake.install(t)

			handled := waitForPRWithForgeCLI(t.Context(), &fake, "main", "kubeaid-demo", "(cluster/demo) : update")

			assert.Equal(t, tc.wantHandled, handled)
			assert.Equal(t, 1, fake.opened)
			assert.Equal(t, tc.wantHandled, fake.asked, "asks only once the PR is open")
			assert.Equal(t, tc.wantMerges, fake.merges)
			assert.Equal(t, tc.wantStateCalls, fake.stateCalls)
			assert.Equal(t, "(cluster/demo) : update", fake.title)
		})
	}
}

func TestMergeHereSelect_ShowsBothOptions(t *testing.T) {
	mergeHere := true
	form := ui.NewForm(huh.NewGroup(
		mergeHereSelect(&fakePRForge{}, &forge.PR{Number: 7, URL: "https://github.com/acme/cfg/pull/7"}, &mergeHere),
	)).WithWidth(160)
	form.Init()
	view := form.View()

	assert.Contains(t, view, "> Merge it here with gh", "the selected option is shown and marked")
	assert.Contains(t, view, "I'll merge it on GitHub")
}

func TestPRTitle(t *testing.T) {
	assert.Equal(t, "(cluster/demo) : created / updated KubeAid config files",
		prTitle("(cluster/demo) : created / updated KubeAid config files\n\nCo-authored-by: someone"))
	assert.Equal(t, "one line", prTitle("  one line  "))
}
