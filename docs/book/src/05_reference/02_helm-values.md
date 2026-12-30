# Helm values

This is the chart's own `values.yaml`, included as it is in the repository, so the comments are
the documentation and the values are the defaults of the commit this book was built from.

[Helm chart installation](../02_installation/02_helm-chart-installation.md) walks through the
values a first install needs. The dependencies' own values go under their names: `nats`,
`cloudnative-pg`, `seaweedfs` and `cluster-plex`.

To see the values of the chart version you have:

```bash
helm show values oci://ghcr.io/mediactl/clustarr/charts/clustarr --version <version>
```

## `values.yaml`

```yaml
{{#include ../../../../charts/clustarr/values.yaml}}
```
