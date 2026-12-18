# GitHub App login

`clusteraid` needs two things from the `kubeaid-config` repository that Git
itself can't give it: deploy keys on the repository, and merged pull requests.
Before this change the operator did both by hand. Now, when the repository is
on github.com, clusteraid logs in to GitHub as the operator and does them
through the REST API. Anything GitHub refuses falls back to the manual step,
with GitHub's reason on screen.

The code is in `pkg/utils/githubapp` (login and API) and
`pkg/config/prompt/github.go` (the questions).

## config generate

The Git step asks which host the repository is on, or goes on, so a new repository is an answer too. Builds without the app skip this
question and ask for the SSH URL, as before.

```
Git host for kubeaid-config:
> GitHub, an existing repo or a new one (recommended)
  GitLab, Gitea or another server           → SSH URL and key questions, keys added by hand
```

On GitHub:

1. Login. The first time on a machine, clusteraid logs in (see
   [Login](#login)). Later runs use the saved token.
2. Pick the repository. The list has the repositories the user reaches
   through the app, sorted so the likely one comes first: `kubeaid` in the
   name, then `config`, then empty repositories, then the most recently
   pushed. Each shows "empty" or when it was last pushed. `/` filters the
   list. With more than 10 repositories it shows the likeliest 8 and
   "Search all N repos…", where part of a name is enough. huh's select can't
   scroll a long list well: with a height set, it keeps the cursor on the top
   row and hides the rows above it. Two more entries:
   - Create a new private repo… asks for the account and the name, opens
     GitHub's new repository page with both filled in, and, when the app sees
     only selected repositories, links the page that gives it the new one.
     clusteraid goes on once the app can see it.
   - A repo that's not listed… opens the app's install page, and the list
     updates once the app sees more repositories.

   A new user may have no repository yet, and the app's install page needs one
   to pick. So the list shows even when the app sees nothing, with creating a
   repository first. Its box then says the two steps in order: create the
   repository, then install the app on it.
3. Deploy keys.

   ```
   Deploy keys:
   > Create new keys and add them for me (recommended)
     Push with my SSH agent (YubiKey), and add the rest for me     ← when the agent holds a key
     Choose the key files myself                                    ← new / your own file / earlier run
   ```

   Argo CD's key is always a key file: the cluster can't use the operator's
   agent. With the SSH agent, clusteraid compares the agent's keys with the
   operator's account keys (`GET /users/{login}/keys`) and the repository's
   deploy keys:

   | Agent key is | clusteraid does |
   |---|---|
   | On the operator's GitHub account | Nothing: it can push already |
   | A deploy key of the repository with write access | Nothing |
   | On neither | Adds it with write access. With several agent keys, it asks which one |

4. After the review. Once the operator answers "Looks good?", the config is
   written and the keys go on the repository. `EnsureDeployKey` is safe to
   repeat: a key that's there already is left alone, and one with the wrong
   access is deleted and added again with the right one, because GitHub can't
   change a deploy key's access in place. If GitHub refuses the new one, the old
   key goes back, so the repository keeps the access it had. The closing screen lists the keys on
   the repository, and only keys GitHub refused are left to add by hand.

Ctrl+C during the login or a wait ends the prompt the same way it does in a
question, so it still offers to save the answers. After the config is written,
Ctrl+C only stops adding keys, and the rest are listed to add by hand.

The list marks repositories the operator isn't an admin of, and puts them last:
GitHub only lets admins add deploy keys, so their keys are listed to add by
hand. When the operator picks "another server", or GitHub can't be reached in
the Git step, the keys are listed to add by hand even for a github.com URL.

## cluster bootstrap and the other commands that push

```mermaid
sequenceDiagram
  participant CLI as clusteraid
  participant GH as GitHub

  CLI->>GH: list refs with the Argo CD key, check push access
  Note over CLI,GH: a refused key is added here too, for configs written by hand
  CLI->>GH: push the branch (SSH)
  CLI->>GH: POST /repos/{owner}/{repo}/pulls
  CLI->>GH: GET /repos/{owner}/{repo}/pulls/{n} (mergeable_state)
  CLI->>GH: PUT /repos/{owner}/{repo}/pulls/{n}/merge (merge commit, else squash)
  CLI->>GH: fetch the default branch, look for its commit
```

1. Bootstrap checks both keys before it creates anything. A key GitHub
   refuses, when the error isn't a network or host key problem, is added and
   checked again. This covers a `general.yaml` written by hand or by an older
   build. When Argo CD's key can push, clusteraid makes it read-only on the
   repository: the key is sealed into the cluster. When it's also the push key,
   as a file or in the SSH agent, it stays writable, and bootstrap warns.
2. After the push, `WaitUntilPRMerged` opens the pull request and merges it
   with a merge commit, or a squash merge when the repository allows no merge
   commits. Then it fetches the default branch and checks that its changes are
   there.
3. Before merging, clusteraid reads the pull request's `mergeable_state`. A
   repository admin's token gets past classic branch protection, so a `blocked`,
   `behind`, `dirty` or `draft` pull request is left to the operator, as is
   anything GitHub refuses. The operator sees the reason, then the pull
   request's link: merge it, then press ENTER. Only `unknown` and "not
   mergeable", which GitHub says while it's still working out the pull
   request, are tried again.

Bootstrap, upgrade, sync, recover and dev env all go through
`WaitUntilPRMerged`. `cluster lockdown` opens its pull request the same way but
doesn't merge it: the operator reviews the firewall change first.

## Login

The token comes from the first of these that works:

1. The token saved by an earlier run, in
   `~/.config/clusteraid/github-token.json` (mode 0600; on macOS under
   `~/Library/Application Support`). It doesn't expire, since the app has user
   token expiry off.
2. A device code. clusteraid shows a short code, and the operator types it at
   `github.com/login/device` on any machine. On a desktop clusteraid opens that
   page too; over SSH (`SSH_CONNECTION` or `SSH_TTY` set) or on Linux without a
   desktop (`DISPLAY` and `WAYLAND_DISPLAY` unset) it only shows the link.

The device code is the only login. It needs no client secret and no listener
on this machine, so it works the same on a laptop, over SSH and in a container.

A run asks for a login at most once. If it fails or the operator presses
Ctrl+C, the rest of the run uses the manual steps. In bootstrap and the other
commands, Ctrl+C there skips GitHub instead of ending the command. Without a
terminal on stdin and stderr, like in CI, there's no login: nobody could enter
the code.

If GitHub answers 401, the saved token was revoked. clusteraid deletes it and
logs in once more. To log out, delete the token file.

If GitHub answers 404 (a private repository) or 403 (a public one), clusteraid
checks whether the app is installed on that repository. The app's token sees a
private repository only through an installation, so a visible private one is
installed; for a public one it checks the owner's installation. If it isn't,
clusteraid opens the app's install page and checks every 3 seconds, for up to
10 minutes. Ctrl+C skips the wait, and a run waits for a repository once: later
calls fall back to the manual steps at once. A repository that doesn't exist
looks the same to the token as a private one without the app, so a mistyped
URL waits too. In an organization, a member's install request waits for an
owner to approve it.

## Why a GitHub App and not an OAuth app

| | GitHub App | OAuth app |
|---|---|---|
| Access | Only the repositories it's installed on, with the permissions below | `repo` scope: every repository the user can reach |
| Deploy key when the user revokes the token | Stays | GitHub deletes it, and Argo CD stops syncing |
| Organizations with OAuth app restrictions | Installed by an owner, once | Blocked until an owner approves it |
| Token | Revoked by the user, or by uninstalling the app | Revoked by the user |

The deploy key row decided it. A cluster must not lose access to its own
repository because someone cleaned up their authorized apps.

## Other options we looked at

- Running `gh`, `glab` or `tea` (PR #172). It works only when one of them is
  installed and logged in, and each has its own output and errors.
- Reading the token `gh` saved. Same dependency, and its storage changes
  between versions.
- `git credential fill`. The token in there may not have the scopes, and the
  helper can stop and ask for a password.
- A personal access token in an environment variable. The operator would have
  to make one by hand. GitHub Actions' own `GITHUB_TOKEN` can't add deploy
  keys, since it never gets the Administration permission.
- Argo CD logging in as a GitHub App instead of a deploy key. Every cluster
  would hold the app's private key.
- GitLab push options or Gitea's `refs/for/<branch>` push to open the pull
  request. Neither works on GitHub, and the deploy key needs the API anyway.
- go-git alone. It can push, but it has no API for deploy keys or pull
  requests, and it can only fast-forward merge.
- Creating the repository through the app. GitHub doesn't reliably let a
  GitHub App create one on a personal account, so clusteraid opens GitHub's
  new repository page instead.

The API calls use `google/go-github`, which was already in `go.sum`. The login
uses `golang.org/x/oauth2`, which has the device flow.

A browser login with a callback on `127.0.0.1` was in an earlier version. GitHub
needs the client secret for its code exchange, so every release would have
carried one. The device code needs none.

## Setting up the app

Obmondo registers the app once, under the Obmondo organization:

| Setting | Value |
|---|---|
| Name | `clusteraid` (the install link uses it; change `githubapp.AppSlug` if it differs) |
| Callback URL | None |
| Expire user authorization tokens | Off (refreshing a token needs the client secret) |
| Enable Device Flow | On |
| Webhook | Off |
| Repository permissions | Administration: write (deploy keys), Contents: write, Pull requests: write |
| Where can it be installed | Any account |

The release workflow passes the client ID to GoReleaser, which sets
`githubapp.ClientID` with `-ldflags -X`. The client ID isn't a secret, so it's
a repository variable, `KUBEAID_GITHUB_APP_CLIENT_ID` (`vars` in GitHub
Actions). The app has no client secret to store.

A build without the client ID, such as `go build` or a fork's release, never
logs in. It asks for the SSH URL and prints the keys and the compare link, as
before.

## Tests

The unit tests in `pkg/utils/githubapp` run against an `httptest` server. The
e2e tests in `e2e/prompt/github_test.go` build the prompt with the app's
`ClientID`, `webURL` and `apiBaseURL` set by `-ldflags -X` to a fake GitHub,
and drive the whole Git step: the device login, the repository list and its
search, the three key choices and the SSH agent checks.

## What it doesn't cover

- GitLab, Gitea and GitHub Enterprise Server. The app exists on github.com
  only. These keep the manual steps.
- Pushing with the token. clusteraid still pushes over SSH with the push key
  or the agent. Pushing over HTTPS with the token would leave only Argo CD's
  key, and is a separate change.
- Storing the token in the OS keyring. It's a 0600 file, like the fallback
  `gh` uses.
