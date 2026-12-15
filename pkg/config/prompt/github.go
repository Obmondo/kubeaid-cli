// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"

	configpkg "github.com/Obmondo/clusteraid/pkg/config"
	"github.com/Obmondo/clusteraid/pkg/utils/githubapp"
	"github.com/Obmondo/clusteraid/pkg/utils/ui"
)

const (
	repoOnGitHub  = "github"
	repoElsewhere = "elsewhere"

	// GitHub repo names can't start with +, so these never clash with a repo.
	pickCreate    = "+create"
	pickNotListed = "+not-listed"
	pickSearch    = "+search"

	// A list with more repos than repoListMax shows only the likeliest repoListShown, and a search.
	// huh's select can't scroll a long list well: with a height set, it keeps the cursor on the top
	// row and hides the rows above it.
	repoListMax   = 10
	repoListShown = 8

	keysCreate = "create"
	keysAgent  = "agent"
	keysCustom = "custom"
)

// gitHubRepoName is what GitHub takes as a repo name.
var gitHubRepoName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

var (
	tickStyle    = lipgloss.NewStyle().Foreground(ui.Success)
	warningStyle = lipgloss.NewStyle().Foreground(ui.WarningColour)
)

// githubContext is cancelled by Ctrl+C. Outside a form, Ctrl+C would end the process before the
// prompt can offer to save the answers so far.
func githubContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// abortedOr is huh's abort when Ctrl+C cancelled ctx, so the prompt exits the way it does in a form.
func abortedOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return huh.ErrUserAborted
	}
	return err
}

func warn(message string) {
	fmt.Fprintln(os.Stderr, warningStyle.Render("  ⚠ "+message))
}

// runGitHubForm is the Git step for a repo on GitHub: log in, pick the repo, and pick how the keys are
// made. It's false when the repo is on another server, or GitHub can't be reached, and the caller asks
// for the SSH URL instead.
func runGitHubForm(cfg *PromptedConfig, detected *autoDetectedConfig, plan gitSSHFormPlan) (bool, error) {
	where := repoOnGitHub
	if cfg.KubeaidConfigForkURL != "" && !githubapp.Enabled(cfg.KubeaidConfigForkURL) {
		where = repoElsewhere
	}
	err := ui.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Where's your kubeaid-config repo?").
			Options(
				huh.NewOption("On GitHub (recommended)", repoOnGitHub),
				huh.NewOption("On GitLab, Gitea or another server", repoElsewhere),
			).
			Value(&where),
	).Title("Git / SSH").Description(docsLink("setup/git-ssh-keys.md"))).Run()
	// Another server, or a GitHub that can't be reached: the keys are listed to add by hand, whatever
	// URL the operator types next.
	cfg.KeysByHand = where == repoElsewhere
	if err != nil || where == repoElsewhere {
		return false, err
	}

	ctx, stop := githubContext()
	defer stop()

	repo, err := pickGitHubRepo(ctx, cfg)
	if err != nil {
		if err = abortedOr(ctx, err); errors.Is(err, huh.ErrUserAborted) {
			return false, err
		}
		warn(err.Error() + ". Enter the repo's SSH URL instead.")
		cfg.KeysByHand = true
		return false, nil
	}
	cfg.KubeaidConfigForkURL = repo.SSHURL
	if repo.NotAdmin {
		warn("You're not an admin of " + repo.FullName + ", so clusteraid can't add deploy keys to it: " +
			"an admin adds the keys listed at the end.")
	}

	// Ctrl+C during a check in pickGitHubKeys only shows as a cancelled context.
	if err := pickGitHubKeys(ctx, cfg, detected, plan); err != nil || ctx.Err() != nil {
		return false, abortedOr(ctx, err)
	}
	return true, nil
}

// pickGitHubRepo lists the repos the user reaches through the app, with a way to create one or give
// the app another.
func pickGitHubRepo(ctx context.Context, cfg *PromptedConfig) (githubapp.Repo, error) {
	if _, err := githubapp.Token(ctx); err != nil {
		return githubapp.Repo{}, fmt.Errorf("couldn't log in to GitHub: %w", err)
	}
	access, err := githubapp.ListAccess(ctx)
	if err != nil {
		return githubapp.Repo{}, err
	}
	picked := ""
	if current, ok := gitHubRepo(cfg.KubeaidConfigForkURL); ok {
		picked = current.Owner + "/" + current.Repository
	}
	for {
		sortRepos(access.Repos)
		description := "clusteraid only changes k8s/<cluster>/ in it."
		switch {
		// A new user may have no repo yet, and the app's install page needs one to pick.
		case len(access.Repos) == 0:
			description = "The " + githubapp.AppSlug + " app can't see any of your repos yet."
		case len(access.Repos) > repoListMax:
			description = fmt.Sprintf("The %d likeliest of your %d repos. clusteraid only changes k8s/<cluster>/ in it.",
				repoListShown, len(access.Repos))
		}
		if err := ui.NewForm(huh.NewGroup(
			huh.NewSelect[string]().
				Title("Which repo?").
				Description(description).
				Options(repoOptions(access.Repos, time.Now())...).
				Value(&picked),
		)).Run(); err != nil {
			return githubapp.Repo{}, err
		}
		if picked == pickSearch {
			if picked, err = searchRepos(access.Repos); err != nil {
				return githubapp.Repo{}, err
			}
		}

		switch picked {
		case pickCreate:
			return createGitHubRepo(ctx, access)
		case pickNotListed:
			if access, err = waitForAppAccess(ctx, access, "Give the "+githubapp.AppSlug+" GitHub App access to the repo"); err != nil {
				return githubapp.Repo{}, err
			}
			picked = ""
		default:
			for _, repo := range access.Repos {
				if repo.FullName == picked {
					return repo, nil
				}
			}
		}
	}
}

// waitForAppAccess opens the app's install page, and waits until the user reaches more repos.
func waitForAppAccess(ctx context.Context, access githubapp.Access, title string) (githubapp.Access, error) {
	box := githubapp.ActionBox(title, githubapp.InstallURL(),
		"Pick your account or organization at the link below, then the repos the app may see.",
		"Only the kubeaid-config repo is enough. In an organization, an owner may have to approve it.",
		"",
		keysHintStyle.Render("The list updates by itself.  •  Ctrl+C to stop"),
	)
	githubapp.OpenInBrowser(githubapp.InstallURL())
	return githubapp.WaitForNewRepo(ctx, access.Repos, box)
}

// sortRepos puts the likely ones first: kubeaid in the name, then config, then empty repos. Among
// those, the most recently pushed come first.
func sortRepos(repos []githubapp.Repo) {
	rank := func(repo githubapp.Repo) int {
		name := strings.ToLower(repo.FullName)
		switch {
		case strings.Contains(name, "kubeaid"):
			return 0
		case strings.Contains(name, "config"):
			return 1
		case repo.Empty:
			return 2
		default:
			return 3
		}
	}
	// Keys can't be added to a repo the user isn't an admin of, so those go last.
	adminRank := func(repo githubapp.Repo) int {
		if repo.NotAdmin {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(repos, func(a, b githubapp.Repo) int {
		return cmp.Or(cmp.Compare(adminRank(a), adminRank(b)), cmp.Compare(rank(a), rank(b)), b.PushedAt.Compare(a.PushedAt))
	})
}

// repoOptions is a repo per line with a hint, then creating a repo and giving the app another.
func repoOptions(repos []githubapp.Repo, now time.Time) []huh.Option[string] {
	if len(repos) == 0 {
		return []huh.Option[string]{
			huh.NewOption("Create a new private repo…", pickCreate),
			huh.NewOption("A repo I already have…", pickNotListed),
		}
	}
	shown := repos
	if len(repos) > repoListMax {
		shown = repos[:repoListShown]
	}
	width := 0
	for _, repo := range shown {
		width = max(width, len(repo.FullName))
	}
	options := make([]huh.Option[string], 0, len(shown)+3)
	for _, repo := range shown {
		label := strings.TrimRight(fmt.Sprintf("%-*s   %s", width, repo.FullName, repoHint(repo, now)), " ")
		options = append(options, huh.NewOption(label, repo.FullName))
	}
	if len(shown) < len(repos) {
		options = append(options, huh.NewOption(fmt.Sprintf("Search all %d repos…", len(repos)), pickSearch))
	}
	return append(options,
		huh.NewOption("Create a new private repo…", pickCreate),
		huh.NewOption("A repo that's not listed…", pickNotListed),
	)
}

// searchRepos asks for a repo by name. Ctrl+E completes it, from owner/name or the bare name.
func searchRepos(repos []githubapp.Repo) (string, error) {
	var suggestions []string
	for _, repo := range repos {
		_, name, _ := strings.Cut(repo.FullName, "/")
		suggestions = append(suggestions, repo.FullName, name)
	}
	slices.Sort(suggestions)
	suggestions = slices.Compact(suggestions)

	var typed, picked string
	err := ui.NewForm(huh.NewGroup(
		huh.NewInput().
			Title("Repo name:").
			Description("Part of its name is enough. Ctrl+E completes it.").
			Suggestions(suggestions).
			Value(&typed).
			Validate(func(typed string) error {
				var err error
				picked, err = findRepo(repos, typed)
				return err
			}),
	)).Run()
	return picked, err
}

// findRepo is the repo called typed, as owner/name or name. Short of that, part of a name is enough
// when only one repo has it.
func findRepo(repos []githubapp.Repo, typed string) (string, error) {
	typed = strings.ToLower(strings.TrimSpace(typed))
	if typed == "" {
		return "", errRequired
	}
	var named, containing []string
	for _, repo := range repos {
		fullName := strings.ToLower(repo.FullName)
		_, name, _ := strings.Cut(fullName, "/")
		switch {
		case fullName == typed:
			return repo.FullName, nil
		case name == typed:
			named = append(named, repo.FullName)
		case strings.Contains(fullName, typed):
			containing = append(containing, repo.FullName)
		}
	}
	matches := named
	if len(matches) == 0 {
		matches = containing
	}
	switch {
	case len(matches) == 1:
		return matches[0], nil
	case len(matches) == 0:
		return "", fmt.Errorf("the %s app can't see a repo with %q in its name", githubapp.AppSlug, typed)
	case len(matches) > 4:
		return "", fmt.Errorf("%d repos match, like %s: type more of the name", len(matches), strings.Join(matches[:3], ", "))
	default:
		return "", fmt.Errorf("%s match: type more of the name", strings.Join(matches, ", "))
	}
}

func repoHint(repo githubapp.Repo, now time.Time) string {
	switch {
	case repo.NotAdmin:
		return "you're not an admin: keys added by hand"
	case repo.Empty:
		return "empty"
	case repo.PushedAt.IsZero():
		return ""
	}
	days := int(now.Sub(repo.PushedAt).Hours() / 24)
	switch {
	case days < 1:
		return "updated today"
	case days == 1:
		return "updated yesterday"
	case days < 60:
		return fmt.Sprintf("updated %d days ago", days)
	default:
		return fmt.Sprintf("updated %d months ago", days/30)
	}
}

// createGitHubRepo asks for the account and name, opens GitHub's new repo page filled in, and waits
// until the app can see the new repo.
func createGitHubRepo(ctx context.Context, access githubapp.Access) (githubapp.Repo, error) {
	owners := []huh.Option[string]{huh.NewOption(access.User, access.User)}
	for _, account := range access.Accounts {
		if account.Login != access.User {
			owners = append(owners, huh.NewOption(account.Login, account.Login))
		}
	}
	owner, name := access.User, "kubeaid-config"
	taken := func(owner, name string) bool {
		return slices.ContainsFunc(access.Repos, func(repo githubapp.Repo) bool {
			return strings.EqualFold(repo.FullName, owner+"/"+name)
		})
	}
	if taken(owner, name) {
		name = ""
	}

	fields := []huh.Field{}
	if len(owners) > 1 {
		fields = append(fields, huh.NewSelect[string]().Title("Create it on:").Options(owners...).Value(&owner))
	}
	fields = append(fields, huh.NewInput().
		Title("Name of the new repo:").
		Value(&name).
		Validate(func(name string) error {
			name = strings.TrimSpace(name)
			switch {
			case name == "":
				return errRequired
			case !gitHubRepoName.MatchString(name) || name == "." || name == "..":
				return errors.New("GitHub repo names take letters, digits, '.', '-' and '_'")
			case taken(owner, name):
				return errors.New("you have this repo already: pick it from the list instead")
			}
			return nil
		}))
	if err := ui.NewForm(huh.NewGroup(fields...)).Run(); err != nil {
		return githubapp.Repo{}, err
	}
	name = strings.TrimSpace(name)

	// The app sees the new repo by itself only when it sees all of the account's repos. The links go
	// under the box, where the terminal keeps each one whole.
	newRepoURL := githubapp.NewRepoURL(owner, name)
	links := []string{newRepoURL}
	lines := []string{"Create " + owner + "/" + name + " at the link below. Keep it private and empty."}
	switch account, installed := findAccount(access, owner); {
	case !installed:
		links = append(links, githubapp.InstallURL())
		lines = []string{
			"1. Create " + owner + "/" + name + " at the first link below. Keep it private and empty.",
			"2. Then install the " + githubapp.AppSlug + " app on it, with only this repo, at the second.",
		}
	case !account.AllRepos:
		links = append(links, account.SettingsURL)
		lines = []string{
			"1. Create " + owner + "/" + name + " at the first link below. Keep it private and empty.",
			"2. Then give the " + githubapp.AppSlug + " app access to it at the second.",
		}
	}
	lines = append(lines, "", keysHintStyle.Render("clusteraid goes on by itself once the app can see the repo.  •  Ctrl+C to stop"))

	githubapp.OpenInBrowser(newRepoURL)
	if err := githubapp.WaitForRepo(ctx, owner, name,
		githubapp.ActionBoxLinks("Create the repo on GitHub", links, lines...)); err != nil {
		return githubapp.Repo{}, err
	}
	return githubapp.Repo{FullName: owner + "/" + name, SSHURL: "git@github.com:" + owner + "/" + name + ".git", Empty: true}, nil
}

func findAccount(access githubapp.Access, login string) (githubapp.Account, bool) {
	for _, account := range access.Accounts {
		if strings.EqualFold(account.Login, login) {
			return account, true
		}
	}
	return githubapp.Account{}, false
}

// pickGitHubKeys asks how the keys are made. clusteraid adds them to the repo after the review.
func pickGitHubKeys(ctx context.Context, cfg *PromptedConfig, detected *autoDetectedConfig, plan gitSSHFormPlan) error {
	if !plan.deployKey && !plan.pushKey {
		return nil
	}
	choice := keysCreate
	options := []huh.Option[string]{huh.NewOption("Create new keys and add them for me (recommended)", keysCreate)}
	if plan.pushKey && detected.SSHAgentAvail {
		options = append(options, huh.NewOption("Push with my SSH agent (YubiKey), and add the rest for me", keysAgent))
	}
	options = append(options, huh.NewOption("Choose the key files myself", keysCustom))
	for {
		if err := ui.NewForm(huh.NewGroup(
			huh.NewSelect[string]().
				Title("Deploy keys:").
				Description("ArgoCD reads the repo with its own read-only key, and clusteraid pushes with another.").
				Options(options...).
				Value(&choice),
		)).Run(); err != nil {
			return err
		}
		// The agent was checked when the prompt started: a YubiKey can be unplugged by now.
		if choice != keysAgent || len(agentPublicKeys()) > 0 {
			break
		}
		warn("Your SSH agent holds no keys now. Load one with ssh-add, or pick another option.")
	}

	switch choice {
	case keysCustom:
		return runRepoAndKeysForm(cfg, detected, plan, false)
	case keysAgent:
		if err := createNewKeys(cfg, plan, false); err != nil {
			return err
		}
		cfg.UseSSHAgent, cfg.SSHKeyPath = true, ""
		return pickAgentPushKey(ctx, cfg)
	default:
		return createNewKeys(cfg, plan, true)
	}
}

// createNewKeys makes the keys the plan asks for, at the default paths or the next free -2, -3 path.
// The push key is left out when the agent pushes.
func createNewKeys(cfg *PromptedConfig, plan gitSSHFormPlan, pushKey bool) error {
	create := func(use string) (string, error) {
		keyPath := "~/.ssh/" + configpkg.ClusterKeyName(cfg.ClusterName, use)
		if foundKey(keyPath, "") != "" {
			keyPath = freeKeyPath(keyPath)
		}
		return keyPath, createClusterKey(keyPath, configpkg.DeployKeyTitle(keyPath, cfg.ClusterName, use))
	}
	var err error
	if plan.deployKey {
		if cfg.KubeaidConfigDeployKeyPath, err = create("argocd"); err != nil {
			return err
		}
	}
	if plan.pushKey && pushKey {
		if cfg.SSHKeyPath, err = create("push"); err != nil {
			return err
		}
	}
	return nil
}

// pickAgentPushKey finds the agent's key that can push already. When none can, the only key is the
// one to add, and with several the operator picks.
func pickAgentPushKey(ctx context.Context, cfg *PromptedConfig) error {
	agentKeys := agentPublicKeys()
	canPush, err := githubapp.AgentKeyThatCanPush(ctx, cfg.KubeaidConfigForkURL, agentKeys)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		warn("couldn't check your SSH agent's keys: " + err.Error())
	case len(agentKeys) == 0:
		return errors.New("your SSH agent holds no keys now: load one with ssh-add, then run config generate again")
	case canPush != "":
		// Kept so the review names it. After the review it's checked again, and isn't added.
		cfg.AgentPushKey = canPush
		fmt.Println(tickStyle.Render("  ✓ ") + "Your SSH agent's key " + keyLabel(canPush) +
			" can push to " + repoDisplayName(cfg.KubeaidConfigForkURL) + " already.")
	case len(agentKeys) == 1:
		cfg.AgentPushKey = agentKeys[0]
	default:
		options := make([]huh.Option[string], 0, len(agentKeys))
		for _, key := range agentKeys {
			options = append(options, huh.NewOption(keyLabel(key), key))
		}
		cfg.AgentPushKey = agentKeys[0]
		return ui.NewForm(huh.NewGroup(
			huh.NewSelect[string]().
				Title("Which key in your SSH agent do you push with?").
				Description("None of them can push to the repo yet. clusteraid adds this one, with write access.").
				Options(options...).
				Value(&cfg.AgentPushKey),
		)).Run()
	}
	return nil
}

// keyMaterial is the base64 part of an authorized_keys line, the part that tells two keys apart.
func keyMaterial(authorizedKey string) string {
	if fields := strings.Fields(authorizedKey); len(fields) >= 2 {
		return fields[1]
	}
	return authorizedKey
}

// keyLabel names an authorized_keys line by its comment, like cardno:13_819_986, or by its type and
// the end of the key when it has none.
func keyLabel(authorizedKey string) string {
	fields := strings.Fields(authorizedKey)
	switch {
	case len(fields) >= 3:
		return strings.Join(fields[2:], " ")
	case len(fields) == 2 && len(fields[1]) > 8:
		return fields[0] + " …" + fields[1][len(fields[1])-8:]
	default:
		return authorizedKey
	}
}

// addKeysOnGitHub adds the keys to the repo after the review. It returns the titles of the deploy keys
// on the repo, a line about the SSH agent's key when it can push without one, and the keys left for
// the operator to add by hand: the ones GitHub refused, and all that were left when Ctrl+C stopped it.
// The config is written by then, so Ctrl+C doesn't abort the prompt.
func addKeysOnGitHub(cfg *PromptedConfig, keys []newDeployKey) (onRepo []string, agentNote string, byHand []newDeployKey) {
	ctx, stop := githubContext()
	defer stop()
	stopped := func() bool {
		if ctx.Err() != nil {
			warn("Stopped adding the deploy keys. Add the rest by hand.")
			return true
		}
		return false
	}

	// One login for all the keys: without it, each key would ask again.
	if _, err := githubapp.Token(ctx); err != nil {
		if !stopped() && !errors.Is(err, githubapp.ErrNoLogin) {
			warn("couldn't log in to GitHub: " + err.Error() + ". Add the keys by hand.")
		}
		return nil, "", keys
	}

	// A key in a file that's also in the agent is ArgoCD's key: it stays read-only, and isn't the push key.
	fileKeys := map[string]bool{}
	for _, key := range keys {
		if !key.agent {
			fileKeys[keyMaterial(key.authorizedKey)] = true
		}
	}
	var agentKeys []newDeployKey
	for i, key := range keys {
		if key.agent {
			if !fileKeys[keyMaterial(key.authorizedKey)] {
				agentKeys = append(agentKeys, key)
			}
			continue
		}
		_, err := githubapp.EnsureDeployKey(ctx, cfg.KubeaidConfigForkURL, key.name, key.authorizedKey, !key.write)
		if stopped() {
			return onRepo, "", append(byHand, keys[i:]...)
		}
		if err != nil {
			warn(err.Error())
			byHand = append(byHand, key)
			continue
		}
		onRepo = append(onRepo, key.name)
	}
	if len(agentKeys) == 0 {
		return onRepo, "", byHand
	}

	// The agent's key picked in the Git step, or all of them on a resumed prompt. A key that can push
	// already, on the operator's account or the repo, needs no deploy key.
	agentLines := []string{cfg.AgentPushKey}
	if cfg.AgentPushKey == "" || fileKeys[keyMaterial(cfg.AgentPushKey)] {
		agentLines = agentLines[:0]
		for _, key := range agentKeys {
			agentLines = append(agentLines, key.authorizedKey)
		}
	}
	canPush, err := githubapp.AgentKeyThatCanPush(ctx, cfg.KubeaidConfigForkURL, agentLines)
	switch {
	case stopped():
		return onRepo, "", append(byHand, agentKeys...)
	case err != nil:
		warn("couldn't check your SSH agent's keys: " + err.Error())
		return onRepo, "", append(byHand, agentKeys...)
	case canPush != "":
		return onRepo, "Pushes with your SSH agent's key " + keyLabel(canPush) + ", which can push already.", byHand
	case len(agentLines) > 1:
		return onRepo, "", append(byHand, agentKeys...)
	}

	pushKey := agentLines[0]
	name := configpkg.ClusterKeyName(cfg.ClusterName, "push")
	_, err = githubapp.EnsureDeployKey(ctx, cfg.KubeaidConfigForkURL, name, pushKey, false)
	pushByHand := newDeployKey{name: name, authorizedKey: pushKey, write: true, agent: true}
	switch {
	case stopped():
		return onRepo, "", append(byHand, pushByHand)
	case err != nil:
		warn(err.Error())
		return onRepo, "", append(byHand, pushByHand)
	}
	return append(onRepo, name), "Pushes with your SSH agent's key " + keyLabel(pushKey) + ".", byHand
}
