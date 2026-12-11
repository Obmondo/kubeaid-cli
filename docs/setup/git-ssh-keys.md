# Git and SSH keys

kubeaid-cli and Argo CD both reach your `kubeaid-config` repository over SSH,
each with its own deploy key. A deploy key works on one repository only, so
the keys `config generate` creates can't reach anything else in your Git
account. A key you bring yourself, as a file or in your SSH agent, reaches
whatever your account lets it.

| Key | Used by | Stored | Access |
|---|---|---|---|
| Push key | kubeaid-cli, at bootstrap and in later commands that push, such as `cluster upgrade` | A file on your machine, or your SSH agent | Read and write |
| Argo CD deploy key | Argo CD, inside the cluster | A file on your machine, sealed into the cluster at bootstrap | Read only |

## Create the keys

`kubeaid-cli config generate` asks for your repository, then asks about each
key. Pick **Create a new key** for both. It writes:

- `~/.ssh/kubeaid-<cluster>-argocd`, the Argo CD deploy key
- `~/.ssh/kubeaid-<cluster>-push`, the push key

and a `.pub` file next to each. It doesn't write over a file that already
exists: when a key is already at that path, from an earlier run, the
question starts on **Use the key at <path>** instead. At the end it prints
the public key and title of each key to add, keys you already had included.
Skip any that are on the repository already. If you miss them, they're in the
`.pub` files:

```sh
cat ~/.ssh/kubeaid-<cluster>-argocd.pub ~/.ssh/kubeaid-<cluster>-push.pub
```

## Add the keys to the repository

Add both public keys to your `kubeaid-config` repository as deploy keys. The
push key needs write access, the Argo CD key must not have it.

When a forge CLI is installed and logged in to the repository's host
([`gh`](https://cli.github.com/) for GitHub, [`glab`](https://gitlab.com/gitlab-org/cli)
for GitLab, [`tea`](https://gitea.com/gitea/tea) for Gitea), `config generate`
asks **Add both keys to `<owner>/<repo>` with gh?** (or glab, or tea). The
answer defaults to No. On yes it adds each key through the CLI's API, with write
access off for the Argo CD key and on for the push key. It uses your own login
and stores nothing. GitHub removes keys added with `gh` if that `gh` token is
revoked, and the cluster then stops syncing, so for a long-lived cluster add the
Argo CD key by hand. Keys already on the repository are left alone. A key the
forge refuses, a key from your SSH agent, or a no, is printed to add by hand as
below.

| Host | Where | Write access setting |
|---|---|---|
| GitHub | Repository → **Settings** → **Deploy keys** → **Add deploy key** | **Allow write access** |
| GitLab | Project → **Settings** → **Repository** → **Deploy keys** | **Grant write permissions to this key** |
| Gitea | Repository → **Settings** → **Deploy Keys** → **Add Deploy Key** | **Enable Write Access** |

GitHub accepts a key as a deploy key on one repository only, and you can't
change the access of a key you already added: delete it and add it again.

## When bootstrap stops

Bootstrap checks both keys first, before it creates a cluster or any cloud
resources. `kubeaid-cli config check` runs the same checks on their own, and
lists every result instead of stopping at the first. If a check fails, it stops and says why: the key isn't on the
repository, the URL is wrong, the host key isn't in `git.knownHosts`, or the
Git server can't be reached.

| Message | What to do |
|---|---|
| `ArgoCD's deploy key can't read <repo>` | The Argo CD key isn't on the repository. Add it, with write access off |
| `kubeaid-cli can't push to <repo> with <key>` | The push key isn't on the repository, or has write access off. Add it with write access on |
| `kubeaid-cli can't push to <repo> with your SSH agent's keys` | The first agent key the server knows can't push to the repository. Check with `ssh -T git@github.com`, or switch to a push key as shown below |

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
**Use my SSH agent**. kubeaid-cli then pushes with a key the agent holds,
writes `git.useSSHAgent: true`, and creates no push key file. Argo CD can't
use the agent, so it still needs its own key.

At the end, `config generate` prints the agent's key (from `ssh-add -L`) as
the push key, with write access on. There's no `gh` command for it, because
there's no key file to point it at: paste the key on the repository's deploy
key page instead.

If the agent holds more than one key, it prints them all: add only the one you
push with. kubeaid-cli offers the Git server every key in the agent, and the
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

With a YubiKey, expect a touch request each time kubeaid-cli clones, fetches,
pushes or checks push access, depending on the key's touch policy. While it
waits, kubeaid-cli prints `👉 Tap YubiKey to …`. It does this for OpenPGP-card
keys served by gpg-agent (`cardno:` in `ssh-add -l`) and for FIDO2 keys
(`sk-ssh-ed25519` or `sk-ecdsa`).

Running as root works the same, as long as root's shell has `SSH_AUTH_SOCK`
pointing at the agent. `sudo` drops it unless you keep it, for example
`sudo --preserve-env=SSH_AUTH_SOCK kubeaid-cli …`.

A `general.yaml` from an older kubeaid-cli may push with the agent too. To
switch it to a push key, make one with the `ssh-keygen` command above, add it
with write access on, and set `git.useSSHAgent: false` and
`git.privateKeyFilePath` to its path.
