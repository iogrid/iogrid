# Schemas of Kubernetes

What `scripts/kubeval.sh` validates our manifests against: one file for each kind that we
use, of the Kubernetes version that prod runs, strict (a field that does not exist is an
error).

- **Source**: [yannh/kubernetes-json-schema](https://github.com/yannh/kubernetes-json-schema),
  made from the OpenAPI definitions of Kubernetes. The commit is in the script. The files
  are as they are there: `git hash-object` gives the same name as in that repository.
- **Licence**: Apache 2.0, see [`LICENSE`](LICENSE); Kubernetes has the same.
- **A kind is missing, or a new version**: `scripts/kubeval.sh --fetch <manifest>...` gets
  what the manifests need. Nobody edits a file here by hand.
