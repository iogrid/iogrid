# image-roller

Brings the images that `main` names to the cluster: a CronJob, one round every quarter of an
hour. How to look, hold it, roll by hand and go back:
[`docs/operator/image-roller.md`](../../../docs/operator/image-roller.md).

It can change the digest of an image of ours and three annotations, in the workloads of its
list, and nothing else. Three things hold that, each without the other two: the program
writes nothing else (`internal/roller/object.go`), its role names each workload, and a
ValidatingAdmissionPolicy refuses the rest
([`infra/k8s/base/image-roller`](../../../infra/k8s/base/image-roller)).

| File in `internal/roller` | What it does |
|---|---|
| `list.go` | the list of the workloads, the only one |
| `github.go` | what `main` names: all files out of one archive, so of one commit |
| `object.go` | what a file and a workload say, and which image is one of ours |
| `cluster.go` | the few calls to the API server |
| `roller.go` | one round: one workload after the other, and back when a new image does not get ready |
| `itself.go` | how it replaces itself without locking itself out |

## Rules

1. Every change names the version of the object that was read. If somebody else was faster,
   it is refused, and the program reads again.
2. The change that brings a new image writes the one from before into an annotation. So a
   run that was cut off is finished by the next one.
3. A digest is remembered as broken only when its pod has been on a node for five minutes. A
   pod that finds no node says nothing about its image.
4. A commit older than the one of the last change is not used: a stale copy of `main` brings
   nothing back.
5. What it cannot do it says, goes on with the others, and ends with an error.

## Tests

```bash
cd coordinator/services/image-roller
GOWORK=off go test ./...
GOWORK=off go test -tags=kubernetes -run=TestRealAPIServer ./internal/roller/
```

The first ones have a fake API of Kubernetes and a clock of their own (`testing/synctest`),
and hold the list against the workflows, the role, the files and the script. The second needs
a `kubectl` that is the administrator of a throwaway cluster: it applies the real files and
tries what the policy has to refuse (`.github/workflows/k8s-validate.yml`).
