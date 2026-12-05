# Recovering from a clusterctl move that didn't finish

`kubeaid-cli` moves a cluster's Cluster API objects with `clusterctl move`
twice in the cluster's life:

- `kubeaid-cli cluster bootstrap` moves them from the k3d management cluster
  into the main cluster (the pivot), so that the main cluster manages itself.
- `kubeaid-cli cluster delete main` moves them back into k3d, whose Cluster API
  then deletes the main cluster.

A move that fails partway leaves the Cluster paused. `kubeaid-cli` never
retries a failed move and never unpauses anything on its own: unpausing a side
that is missing objects can make Cluster API recreate them, a new control
plane included. Instead it reports what each side holds and stops. Every
`kubeaid-cli` command that uses Cluster API stops the same way until the move
is sorted out.

## What a move does

1. Checks that the target has the source's Cluster API providers, that the
   Cluster and its Machines are fully provisioned, and that the Cluster isn't
   paused.
2. Pauses the Cluster in the source.
3. Creates every object in the target, in batches: owners before the objects
   they own, so the Cluster is in the first batch. The copies keep the
   source's paused state.
4. Deletes every object from the source, in the reverse order, so the Cluster
   is in the last batch. It marks each object as moved, deletes it, then
   removes its finalizers. The Cluster is paused, so the source's providers
   ignore the deletions and leave the infrastructure alone.
5. Unpauses the Cluster in the target.

While the Cluster is paused, its machines keep running, but Cluster API doesn't
repair, scale or upgrade them.

Before each move, `kubeaid-cli` waits up to 10 minutes for the target's
Cluster API webhooks to answer, because clusterctl stops at the first webhook
that doesn't. If they still don't answer, it stops before the move starts,
with nothing paused. Check the Cluster API provider pods in the target
cluster, then run the command again.

## Reading the report

```text
(14:02) ERROR : clusterctl move into the main cluster failed partway. acme keeps running, but while it's paused Cluster API won't repair, scale or upgrade it.
  clusterctl   : error creating "cluster.x-k8s.io/v1beta2, Kind=Machine" capi-cluster/acme-control-plane-x7k2p: ...
  k3d          : Cluster acme, paused, 23 Cluster API objects
  main cluster : Cluster acme, paused, 9 Cluster API objects
  Either side may be missing objects, ...
```

- `clusterctl` is the error clusterctl returned.
- `k3d` and `main cluster` say whether each side has the Cluster, whether it's
  paused, and how many objects of the kinds clusterctl moves are in the
  `capi-cluster` namespace. Secrets and ConfigMaps aren't counted.
- The log file named at the end of the output also has clusterctl's own log.
  The last "Creating objects in the target cluster" or "Deleting objects from
  the source cluster" line before the error says which step failed.

The kubeconfigs are in the cluster's directory,
`~/.config/kubeaid-cli/<cluster>/`, or the directory you passed with
`--configs-directory`:

- k3d: `kubeconfigs/management/host.yaml`
- main cluster: `kubeconfigs/main.yaml`

The commands below use `acme` as the cluster's name, and are run from that
directory.

Never delete the Cluster on a side where it's active: Cluster API then
deletes the cluster's machines.

To unpause the Cluster on one side, name the resource in full, because
CloudNativePG also has a `Cluster` kind:

```sh
kubectl --kubeconfig kubeconfigs/main.yaml -n capi-cluster \
  patch clusters.cluster.x-k8s.io acme --type merge -p '{"spec":{"paused":false}}'
```

If the Cluster also has the `cluster.x-k8s.io/paused` annotation, remove it:

```sh
kubectl --kubeconfig kubeconfigs/main.yaml -n capi-cluster \
  annotate clusters.cluster.x-k8s.io acme cluster.x-k8s.io/paused-
```

## Comparing the two sides

List the objects of the kinds clusterctl moves on each side, and compare the
lists:

```bash
capi_kinds() {
  kubectl --kubeconfig "$1" get crd -l clusterctl.cluster.x-k8s.io \
    -o jsonpath='{range .items[?(@.spec.scope=="Namespaced")]}{.metadata.name}{"\n"}{end}' |
    grep -v '\.clusterctl\.cluster\.x-k8s\.io$' | paste -sd, -
}
capi_objects() {
  kubectl --kubeconfig "$1" -n capi-cluster get "$(capi_kinds "$1")" -o name | sort
}
diff <(capi_objects kubeconfigs/management/host.yaml) <(capi_objects kubeconfigs/main.yaml)
```

Lines starting with `<` are only in k3d, and lines starting with `>` only in
the main cluster. When `diff` prints only `>` lines, the main cluster has
every object; when it prints only `<` lines, k3d has. When it prints both, a
side created objects of its own while it was active: compare its Machines with
the servers that actually run before you unpause anything.

## Only one side has the Cluster

The Cluster is created in the first batch and deleted in the last. So the
move stopped before it created anything that belongs to the Cluster, or after
it had deleted everything that does: the side with the Cluster has every
object. The side without it may still hold a few objects that don't belong to
the Cluster; the report counts them.

- **k3d has the Cluster:** fix what made the move fail, unpause the Cluster in
  k3d, then run the `kubeaid-cli` command again. What the main cluster still
  holds is overwritten by the next pivot, or deleted with the main cluster.
- **The main cluster has the Cluster:** if k3d still holds objects,
  [remove them](#remove-what-k3d-still-holds). Then unpause the Cluster in the
  main cluster, and run the `kubeaid-cli` command again.

The report prints the exact `kubectl` command to unpause.

## Both sides have the Cluster

The move stopped while it created objects in the target, or while it deleted
them from the source, so either side may be missing objects. Don't unpause
either side until you know which one has every object. The clusterctl error
and the log say which step failed:

- **Creating:** the error starts with `error creating`, `error updating` or
  `error reading resource for`, or the log's last step is "Creating objects in
  the target cluster". Nothing was deleted from the source yet, so the source
  has every object. Fix the cause, unpause the Cluster in the source, then run
  the command again: the move overwrites the copies in the target.
- **Deleting:** the error starts with `error deleting`,
  `error removing finalizers` or `error adding delete-for-move annotation`, or
  the log's last step is "Deleting objects from the source cluster". The
  target has every object.
  - After a failed pivot, the target is the main cluster.
    [Remove what k3d still holds](#remove-what-k3d-still-holds), its Cluster
    included, then unpause the Cluster in the main cluster, and run the
    command again.
  - After a failed `cluster delete main`, the target is k3d. Unpause the
    Cluster in k3d, then run the command again: what's left in the main
    cluster is deleted with it.

If the error and the log don't settle it,
[compare the two sides](#comparing-the-two-sides).

## Remove what k3d still holds

Once the main cluster has every object, what's left in k3d is stale: copies,
or a failed pivot's leftovers. First check that the main cluster has
everything k3d holds: with the functions from
[Comparing the two sides](#comparing-the-two-sides), `diff` must print no line
starting with `<`.

Then remove k3d's objects the way clusterctl does: pause them, mark them as
moved, delete them, and remove their finalizers, so that k3d's providers leave
the infrastructure alone.

```bash
k3d=kubeconfigs/management/host.yaml
kinds=$(capi_kinds "$k3d")
kubectl --kubeconfig "$k3d" -n capi-cluster annotate "$kinds" --all --overwrite \
  cluster.x-k8s.io/paused="" clusterctl.cluster.x-k8s.io/delete-for-move=""
kubectl --kubeconfig "$k3d" -n capi-cluster delete "$kinds" --all --wait=false
kubectl --kubeconfig "$k3d" -n capi-cluster get "$kinds" -o name |
  xargs -r -I{} kubectl --kubeconfig "$k3d" -n capi-cluster patch {} \
    --type merge -p '{"metadata":{"finalizers":null}}'
```

Run the `diff` again: it should print only `>` lines, one for every object in
the main cluster.

## Both sides are active

Two Cluster API instances manage the same machines, and on a side that's
missing objects, Cluster API can recreate them. Pause both now:

```sh
kubectl --kubeconfig kubeconfigs/management/host.yaml -n capi-cluster \
  patch clusters.cluster.x-k8s.io acme --type merge -p '{"spec":{"paused":true}}'
kubectl --kubeconfig kubeconfigs/main.yaml -n capi-cluster \
  patch clusters.cluster.x-k8s.io acme --type merge -p '{"spec":{"paused":true}}'
```

Then [compare the two sides](#comparing-the-two-sides), and unpause only the
one that has every object, as in
[Both sides have the Cluster](#both-sides-have-the-cluster).

## A cluster doesn't answer

While a cluster that may hold the Cluster doesn't answer, `kubeaid-cli` can't
tell where the Cluster is.

- **The main cluster:** if it should be running, make it reachable: connect
  to the VPN, or check its kubeconfig.
- **k3d:** if it's only stopped, start Docker, then k3d's containers. k3d is
  called `mgmt-<cluster>`, unless you passed `--management-cluster-name`:

  ```sh
  docker start $(docker ps -aq --filter label=k3d.cluster=mgmt-acme)
  ```

Then run the command again.

If the main cluster was deleted, remove its kubeconfig so that `kubeaid-cli`
stops looking for it, then run the command again:

```sh
rm kubeconfigs/main.yaml
```

Only remove it when the cluster is really gone: `kubeaid-cli` then acts as if
the cluster was never created, and `kubeaid-cli cluster bootstrap` creates it
anew. If the cluster still runs, that means a second cluster next to it, and on
Hetzner bare metal, reinstalling the servers it runs on.

If k3d was deleted, don't remove its kubeconfig: see [k3d is gone](#k3d-is-gone).

## k3d is gone

If the Cluster is active in the main cluster, the move finished, the main
cluster has every object, and you can recreate k3d whenever a command needs
it. `cluster delete main` does: it moves Cluster API back into k3d first, then
deletes the main cluster from there. Recreate k3d with
`kubeaid-cli devenv create`, then run `kubeaid-cli cluster delete main` again.

If the Cluster is paused in the main cluster, a move didn't finish. The
clusterctl error and the log say whether the main cluster has every object, as
in [Both sides have the Cluster](#both-sides-have-the-cluster).

If the main cluster doesn't have the Cluster, k3d had every object, and they
went with it: nothing manages the main cluster's machines any more. Removing
k3d's kubeconfig won't bring them back: `kubeaid-cli cluster bootstrap` would
then create the cluster anew, next to the machines that still run, and on
Hetzner bare metal reinstall the servers they run on. Instead, delete the
machines with your cloud provider. Then remove the main cluster's kubeconfig,
and run `kubeaid-cli cluster bootstrap` again to create the cluster anew.

For the same reason, `kubeaid-cli cluster delete management` keeps k3d's
kubeconfigs and config while the main cluster doesn't have the Cluster, or
doesn't answer. Once you've removed the main cluster's kubeconfig, it offers to
delete them.
