# Git and SSH keys

clusteraid and Argo CD both reach your `kubeaid-config` repository over SSH,
each with its own deploy key. A deploy key works on one repository only, so
the keys `config generate` creates can't reach anything else in your Git
account. A key you bring yourself, as a file or in your SSH agent, reaches
whatever your account lets it.

| Key | Used by | Stored | Access |
|---|---|---|---|
| Push key | clusteraid, at bootstrap and in later commands that push, such as `cluster upgrade` | A file on your machine, or your SSH agent | Read and write |
| Argo CD deploy key | Argo CD, inside the cluster | A file on your machine, sealed into the cluster at bootstrap | Read only |

## On GitHub

`config generate` asks for the Git host. Pick **GitHub**, for an existing
repository or a new one. The first time on a machine, it shows a short code:
enter it at `github.com/login/device` on any machine. On a desktop it opens
that page for you.

Then pick the repository from the list. `/` filters it, and with many
repositories, **Search all N repos…** finds one by part of its name. **Create a new private
repo…** opens GitHub's new repository page with the name filled in, and **A
repo that's not listed…** opens the clusteraid app's install page, where you
give the app the repository. Either way, clusteraid goes on by itself once
the app can see it.

For the keys:

| Choice | Argo CD key | Push key |
|---|---|---|
| Create new keys and add them for me | New `~/.ssh/kubeaid-<cluster>-argocd` | New `~/.ssh/kubeaid-<cluster>-push` |
| Push with my SSH agent (YubiKey) | New key file | Your agent's key. One already on your GitHub account is used as it is |
| Choose the key files myself | You pick | You pick |

After you confirm the review, clusteraid adds the keys to the repository:
Argo CD's read-only, the push key with write access. A key that's there
already is skipped. The closing screen lists the keys on the repository. If
GitHub refuses one, clusteraid says why and lists that key to add by hand, as
below. Bootstrap then opens and merges its own pull request. See
[GitHub App login](../architecture/github-app-login.md).

Adding deploy keys needs admin access to the repository. In an organization,
an owner may have to approve the clusteraid app first.

## On GitLab, Gitea or another server

Create the repository first, empty and private: clusteraid doesn't create
it. A build without the GitHub App asks this way for a GitHub repository too.
There, the deploy key page is a 404 until the repository exists, so
`config generate` also prints a link to GitHub's new repository page with the
owner and name filled in.

`config generate` asks for the repository's SSH URL, like
`git@gitlab.example.com:you/kubeaid-config.git`. For a GitHub repository you
can paste its address from the browser instead, and clusteraid writes the SSH
URL. Other servers need the SSH URL, because their SSH port can differ from
the web one.

Then it asks about each key. Pick **Create a new key** for both. It writes:

- `~/.ssh/kubeaid-<cluster>-argocd`, the Argo CD deploy key
- `~/.ssh/kubeaid-<cluster>-push`, the push key

and a `.pub` file next to each. It doesn't write over a file that already
exists: when an earlier run left a key at that path, the new key goes to
`kubeaid-<cluster>-argocd-2`, and that is its title on the repository too, so
you can tell the keys of different runs apart. The question still recommends a
new key, and offers the earlier one second as **Use the key from an earlier
run**. Pick that only when the key is on this repository already, for example
when you run `config generate` again for the same cluster. An earlier run's
key may still be in an old cluster, which could then read your new
repository.

At the end it prints the public key and title of each key to add, keys you
already had included. Skip any that are on the repository already. If you miss
them, they're in the `.pub` files:

```sh
cat ~/.ssh/kubeaid-<cluster>-argocd.pub ~/.ssh/kubeaid-<cluster>-push.pub
```

## Add the keys to the repository

Add both public keys to your `kubeaid-config` repository as deploy keys. The
push key needs write access, the Argo CD key must not have it.

| Host | Where | Write access setting |
|---|---|---|
| GitHub | Repository → **Settings** → **Deploy keys** → **Add deploy key** | **Allow write access** |
| GitLab | Project → **Settings** → **Repository** → **Deploy keys** | **Grant write permissions to this key** |
| Gitea | Repository → **Settings** → **Deploy Keys** → **Add Deploy Key** | **Enable Write Access** |

GitHub accepts a key as a deploy key on one repository only, and you can't
change the access of a key you already added: delete it and add it again.

## When bootstrap stops

Bootstrap checks both keys first, before it creates a cluster or any cloud
resources. `clusteraid config check` runs the same checks on their own, and
lists every result instead of stopping at the first. If a check fails,
bootstrap stops and says why: the key isn't on the repository, the URL is
wrong, the host key isn't in `git.knownHosts`, or the Git server can't be
reached.

| Message | What to do |
|---|---|
| `ArgoCD's deploy key can't read <repo>` | The Argo CD key isn't on the repository. Add it, with write access off |
| `clusteraid can't push to <repo> with <key>` | The push key isn't on the repository, or has write access off. Add it with write access on |
| `clusteraid can't push to <repo> with your SSH agent's keys` | The first agent key the server knows can't push to the repository. Check with `ssh -T git@github.com`, or switch to a push key as shown below |

If the Argo CD key can push, bootstrap warns and goes on. Turn its write
access off.

The push check asks the server for push access without pushing. Branch
protection or a pre-receive hook can still refuse the real push later.

## Keys you already have

Pick **Use a key file I already have** to give your own key file. It must have
no passphrase, because no one is there to type it, and be in OpenSSH format,
which `ssh-keygen` writes by default. `config generate` refuses other keys and
says why. Convert an older PEM key (`BEGIN RSA PRIVATE KEY`) with
`ssh-keygen -p -f <key>`.

Don't use your personal key, such as `~/.ssh/id_ed25519`, as the Argo CD key:
it's stored in the cluster. The push key can't be the same file as the Argo CD
key either. `config generate` refuses it, and so does bootstrap if
`general.yaml` has it. Other commands warn and go on, so a cluster made that
way can still be upgraded, recovered or deleted.

To make a key yourself:

```sh
ssh-keygen -t ed25519 -N "" -C kubeaid-demo-push -f ~/.ssh/kubeaid-demo-push
```

The paths end up in `general.yaml`:

```yaml
git:
  useSSHAgent: false
  privateKeyFilePath: /home/you/.ssh/kubeaid-demo-push

cluster:
  argoCD:
    deployKeys:
      kubeaidConfig:
        privateKeyFilePath: /home/you/.ssh/kubeaid-demo-argocd
```

## Pushing with your SSH agent or a YubiKey

When an SSH agent with a key is running, the push key question also offers
**Use my SSH agent**. clusteraid then pushes with a key the agent holds,
writes `git.useSSHAgent: true`, and creates no push key file. Argo CD can't
use the agent, so it still needs its own key.

At the end, `config generate` prints the agent's key (from `ssh-add -L`) as
the push key, with write access on. Paste it on the repository's deploy key
page. Bootstrap doesn't add it, even on GitHub.

If the agent holds more than one key, it prints them all: add only the one you
push with. clusteraid offers the Git server every key in the agent, and the
server takes the first one it knows, even one that can't push to this
repository. Bootstrap's push check then stops before it creates anything. Use
a push key file instead, or remove the other keys from the agent with
`ssh-add -d`.

- If the key is already on your Git account, skip it. It can push to the
  repository already, and GitHub won't take the same key twice.
- If it isn't, add it as a deploy key with write access on. It then works on
  this repository only.

Check the agent can reach your Git host:

```sh
ssh-add -l
ssh -T git@github.com
```

`ssh-add -l` lists the keys the agent holds. `ssh -T git@github.com` only
logs in and out. `Permission denied (publickey)` means GitHub doesn't know
any of them.

With a YubiKey, expect a touch request each time clusteraid clones, fetches,
pushes or checks push access, depending on the key's touch policy. While it
waits, clusteraid prints `👉 Tap YubiKey to …`. It does this for OpenPGP-card
keys served by gpg-agent (`cardno:` in `ssh-add -l`) and for FIDO2 keys
(`sk-ssh-ed25519` or `sk-ecdsa`).

Running as root works the same, as long as root's shell has `SSH_AUTH_SOCK`
pointing at the agent. `sudo` drops it unless you keep it, for example
`sudo --preserve-env=SSH_AUTH_SOCK clusteraid …`.

A `general.yaml` from an older clusteraid may push with the agent too. To
switch it to a push key, make one with the `ssh-keygen` command above, add it
with write access on, and set `git.useSSHAgent: false` and
`git.privateKeyFilePath` to its path.
