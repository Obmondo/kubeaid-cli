# Git and SSH keys

A KubeAid bootstrap uses Git over SSH in two different places, with two
different keys.

| Identity | Used by | When | Where it lives | Access |
|---|---|---|---|---|
| Operator key | You and the CLI | During bootstrap, and in later commands that push to your `kubeaid-config` repository, such as `cluster upgrade` | Your SSH agent (optionally on a YubiKey), or a key file | Read and write |
| Argo CD deploy key | Argo CD inside the cluster | From bootstrap on, to read the same repository | An unencrypted key file, sealed into the cluster by the CLI | Read only |

Keep them separate. The operator key belongs to your Git account. The deploy
key belongs to one repository and can only read it.

## Operator key

The CLI supports two ways to authenticate as you. Exactly one is used.

| Method | When to use it | `general.yaml` |
|---|---|---|
| SSH agent | Passphrase-protected key, or a key on a YubiKey | `git.useSSHAgent: true` |
| Key file | Unencrypted key on disk | `git.privateKeyFilePath: <path>` |

`kubeaid-cli config generate` chooses for you:

- If `SSH_AUTH_SOCK` is set and the agent has at least one key loaded, it
  selects the SSH agent and does not ask about an operator key.
- Otherwise it asks for the path to your private key file.

To force the key-file method on a machine that has an agent running, run
`unset SSH_AUTH_SOCK` in that terminal before `kubeaid-cli config generate`.
Later commands follow `general.yaml`, so the agent no longer matters to them.

A key file must be unencrypted and in OpenSSH format, which `ssh-keygen`
writes by default. A passphrase-protected key, or an older PEM key
(`BEGIN RSA PRIVATE KEY`), is accepted by the prompt, but every `cluster`
command then stops as soon as it reads the config. Load a passphrase-protected
key into an SSH agent and use the agent method instead.

### With a YubiKey

Plug the YubiKey in, add its public key under **GitHub profile → Settings →
SSH and GPG keys**, and confirm the agent can use it:

```sh
ssh-add -l
ssh -T git@github.com
```

`ssh-add -l` lists the identities the agent holds. `ssh -T git@github.com`
is a harmless authentication test. `Permission denied (publickey)` means
GitHub does not know the key.

Depending on the key's touch policy, expect a touch request each time the CLI
clones, fetches or pushes. For an OpenPGP-card key served by gpg-agent, the
CLI prints `👉 Tap YubiKey to …` while it waits; with a FIDO2 (`sk-`) key it
waits without a message.

### Without a YubiKey

Create a key and add its public half under **GitHub profile → Settings →
SSH and GPG keys → New SSH key**:

```sh
ssh-keygen -t ed25519 \
  -f ~/.ssh/kubeaid-operator \
  -C "kubeaid-operator" \
  -N ""
```

`config generate` asks for this file as "Your SSH private key", but only
when no agent with a key is running. The field is pre-filled with
`~/.ssh/id_ed25519` or `~/.ssh/id_rsa` if you have one; replace it with
`~/.ssh/kubeaid-operator`.

## Argo CD deploy key

Argo CD runs inside the cluster and cannot touch a YubiKey or reach your
agent, so it always needs a normal key file of its own:

```sh
ssh-keygen -t ed25519 \
  -f ~/.ssh/kubeaid-argocd \
  -C "kubeaid-argocd" \
  -N ""
```

Add the contents of `~/.ssh/kubeaid-argocd.pub` under **your `kubeaid-config`
repository → Settings → Deploy keys → Add deploy key**. Leave **Allow write
access** off.

Give the private-key path to `config generate` when it asks for the "ArgoCD
deploy key". The field may be pre-filled with one of your own keys, such as
`~/.ssh/id_ed25519`: replace it, or your personal key ends up in the cluster.
The path ends up in `general.yaml` as:

```yaml
cluster:
  argoCD:
    deployKeys:
      kubeaidConfig:
        privateKeyFilePath: /home/you/.ssh/kubeaid-argocd
```

Only the `.pub` half goes to GitHub. Never reuse the operator key as the
deploy key: the deploy key is sealed into the cluster, and the operator key
can push to every repository your account can.
