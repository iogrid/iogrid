# New images: how they get to the cluster

CI writes each new image into the file of its service under `infra/k8s/base`. The CronJob
`image-roller` reads those files from the `main` branch every quarter of an hour (minutes
10, 25, 40, 55) and brings each image that is not live yet, one service after the other. It
changes images and nothing else: a new setting, volume or policy is still applied by hand.

- A new image has 10 minutes to get ready. If it does not, the one from before comes back
  and the digest is remembered as broken: nobody tries it again until `main` names another
  one. The other services roll all the same.
- `web` is not on its list, because another repository applies it. What is on the list:
  [`list.go`](../../coordinator/services/image-roller/internal/roller/list.go).
- It reads the public repository without a key, one call for each run.
- A workload that somebody has paused (`kubectl rollout pause`) is left alone.

## Look

```bash
kubectl -n iogrid get cronjob image-roller -o jsonpath='{.status.lastSuccessfulTime}{"\n"}'
kubectl -n iogrid logs -l app.kubernetes.io/name=image-roller -c image-roller --tail=40
kubectl -n iogrid get deployments,cronjobs -o custom-columns='NAME:.metadata.name,FROM:.metadata.annotations.iogrid\.org/rolled-from,BROKEN:.metadata.annotations.iogrid\.org/roll-broken'
```

**The first line is the one to watch.** A run ends well only when every workload has the
image of `main` and is ready, so a time older than an hour means that something is not done.
The last line of the log says what: `NOT DONE: <names>`, with one line for each reason above
it. The Job of such a run has failed, and the last three are kept.

Nothing raises an alarm by itself yet. `scripts/deploy-cron-heartbeat.sh` reads the log of the
old job and knows nothing of this one: whoever looks at its line looks at this time instead.

| Exit | Means |
|---|---|
| 0 | everything runs the image of `main` |
| 1 | something is not done |
| 2 | started wrongly: not in a pod, or without its service account |
| 3 | somebody holds it |

## Hold it

While you roll by hand:

```bash
kubectl annotate namespace iogrid --overwrite iogrid.org/roll-hold="$(date -u -d '+1 hour' +%Y-%m-%dT%H:%M:%SZ)"
kubectl annotate namespace iogrid iogrid.org/roll-hold-    # done
```

It asks before each change, so a run that is under way stops too. The hold ends by itself.
One that ends more than two hours from now, or is written in another way, is none.

To stop it for longer, suspend the CronJob and end the run that is under way. That is safe
at any moment: the next run takes up what is half done.

```bash
kubectl -n iogrid patch cronjob image-roller -p '{"spec":{"suspend":true}}'
kubectl -n iogrid get jobs    # kubectl -n iogrid delete job image-roller-<number>
```

## Roll by hand

Now, and not at the next quarter of an hour:

```bash
kubectl -n iogrid create job --from=cronjob/image-roller image-roller-now
kubectl -n iogrid delete job image-roller-now    # when it has ended
```

A second run beside it does no harm: each change is refused when somebody else was faster.

Another image than that of `main`, in a hold:

```bash
kubectl -n iogrid set image deployment/<name> <container>=harbor.openova.io/iogrid/<image>@sha256:<digest>
```

After the hold the image of `main` comes back. To keep it away, take it out of `main`. When
that takes too long, say yourself that it is broken:

```bash
kubectl -n iogrid annotate deployment/<name> --overwrite iogrid.org/roll-broken=<the image that main names>
```

Each run then ends with `NOT DONE: <name>`, until `main` names another one.

## Try a broken one again

The image may be good, and something else was away: a database, or the registry. Then

```bash
kubectl -n iogrid annotate deployment/<name> iogrid.org/roll-broken-
```

A node that is full or closed breaks no digest. When a pod finds no node for two minutes,
the image from before comes back and the next run tries the new one again. No run begins on
such a node: its own pod finds no place there either and waits, or its Job ends after 40
minutes.

## Its own new versions

It rolls itself first. Its CronJob has two containers: `image-roller` with the version of
`main`, and `image-roller-before` with the last one that has shown that it can replace
itself. A new version first proves that it can do that too. If it has not after 12 minutes,
because it cannot be pulled, does not start, crashes or has lost a right, the version before
puts itself back. So:

| `image-roller` and `image-roller-before` | Means |
|---|---|
| the same image | nothing is under way |
| different, for one run | a new version runs for the first time |
| the same, and `iogrid.org/roll-broken` on the CronJob | a new version did not work and is gone. All services still roll, and each run ends with `NOT DONE: image-roller` |

Do not apply `cronjob.yaml` again for a new image: both containers would get it, and nobody
would be there to put it back. After another change to that file, put the two images of the
cluster into it first. If ever neither of them runs, give both a good one:

```bash
kubectl -n iogrid set image cronjob/image-roller image-roller=<image> image-roller-before=<image>
```

The next run writes down which image it is and ends with an error. The one after it works.

## What it may do

Its service account may read and patch the workloads of its list by their names, read the
namespace `iogrid`, and list the pods there. The right to patch a Deployment would be the
right to change all of it, so the policy `iogrid-image-roller` lets through only another
digest of the same image and three annotations. It concerns this service account alone.
What the policy cannot know is which digest `main` names.

This has to be refused, by the policy:

```bash
kubectl -n iogrid patch deployment billing-svc --dry-run=server --as=system:serviceaccount:iogrid:image-roller \
  -p '{"spec":{"template":{"spec":{"containers":[{"name":"billing-svc","command":["/bin/sh"]}]}}}}'
```

## Put it into a cluster

From a checkout of `main` in which `cronjob.yaml` has a real digest, not the zeros of the
first commit:

1. The names of the containers have to be those of the list. A Deployment with another one
   is not rolled, and the run says so.

   ```bash
   kubectl -n iogrid get deployments -o custom-columns='NAME:.metadata.name,CONTAINERS:.spec.template.spec.containers[*].name'
   ```
2. The rights and the policy, and the proof above:

   ```bash
   kubectl apply -f infra/k8s/base/image-roller/serviceaccount.yaml -f infra/k8s/base/image-roller/policy.yaml
   ```
   And the proof that the policy lets it do its work on the objects of this cluster, once for
   each Deployment that somebody has changed by hand. It has to say `patched (server dry run)`:

   ```bash
   kubectl -n iogrid patch deployment billing-svc --dry-run=server --as=system:serviceaccount:iogrid:image-roller \
     -p '{"metadata":{"annotations":{"iogrid.org/roll-broken":"x"}}}'
   ```
3. The network policy, out of the installation's own overlay, which knows the address of the
   API server ([RUNBOOKS, section 6](../RUNBOOKS.md#6-network-policies-one-at-a-time)).
4. Stop the old job (below). The two must not run at the same time. Its machine stands in what
   it has rolled last:

   ```bash
   kubectl -n iogrid get deployments -o custom-columns='NAME:.metadata.name,FROM:.metadata.annotations.iogrid\.org/rolled-from'
   ```

   After the next image of `main`, `FROM` of that service has to begin with `image-roller@`. If
   it does not, the old job still runs somewhere.
5. `kubectl apply -f infra/k8s/base/image-roller/cronjob.yaml`, and the first run by hand.

## Back to the script

[`scripts/iogrid-image-reroll-cron.sh`](../../scripts/iogrid-image-reroll-cron.sh) did this
before, from a machine with a credential for the whole cluster. It needs nothing from
`image-roller` and leaves the images of that program alone. Suspend the CronJob, end its run
(above), and start the old job again as its first lines say.

## A new service

It belongs into `list.go`, into the role in `infra/k8s/base/image-roller/serviceaccount.yaml`
and into `scripts/reroll-iogrid-deployments.sh`. The tests of `image-roller` are red until
all of them, the workflows and the files agree.
