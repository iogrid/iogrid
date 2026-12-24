# Schemas of Kubernetes

What `scripts/kubeval.sh` validates our manifests against: one file for each kind that we
use, of the Kubernetes version that prod runs, strict (a field that does not exist is an
error).

- **Source**: [yannh/kubernetes-json-schema](https://github.com/yannh/kubernetes-json-schema),
  made from the OpenAPI definitions of Kubernetes. The commit is in the script. The files
  are as they are there: `git hash-object` gives the same name as in that repository.
- **Licence**: Apache 2.0, see [`LICENSE`](LICENSE) and its
  [full text](LICENSE-APACHE-2.0); Kubernetes has the same.
- **A kind is missing**: `scripts/kubeval.sh --fetch <manifest>...` gets what the manifests
  need. Nobody edits a file here by hand.
- **Prod gets a new version**: this belongs to that change, nothing here notices it. In the
  script, change `KUBERNETES`, and the commit in `SOURCE` to one that has a folder
  `v<version>-standalone-strict`; run `--fetch` with the manifests of all overlays; remove
  the old folder.
