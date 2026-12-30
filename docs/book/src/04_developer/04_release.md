# Releases

Everything is published to the GitHub Container Registry by the
[`release` workflow](https://github.com/mediactl/clustarr/blob/main/.github/workflows/release.yml).

## What is published

| Artifact | Address | Contents |
| --- | --- | --- |
| `clustarr` image | `ghcr.io/mediactl/clustarr` | `manager`, `ui`, `livetv` |
| `native` image | `ghcr.io/mediactl/clustarr/native` | `agent`, `markers`, `transcode`, on FFmpeg's libraries |
| `native-debug` image | `ghcr.io/mediactl/clustarr/native-debug` | The same, with a shell for debugging |
| `e2e-fixtures` image | `ghcr.io/mediactl/clustarr/e2e-fixtures` | The end-to-end suite's stand-in services |
| Helm chart | `oci://ghcr.io/mediactl/clustarr/charts/clustarr` | The chart, at the release's version |

Every image is built for `amd64` and `arm64` on native runners, checked, and joined into one
multi-architecture manifest.

## When

| Event | Images are tagged | Chart |
| --- | --- | --- |
| A push to `main` | `main` and `sha-<short commit>` | Not published |
| A tag `vX.Y.Z` | `X.Y.Z` and `X.Y` (and `X`, from 1.0 on) | Packaged at `X.Y.Z`, pushed, and attached to a GitHub Release |
| A pull request | Built and checked, not pushed | Linted and rendered |

A pull request that touches only documentation skips the image builds.

## Cutting a release

1. Make sure `main` is green: the [CI jobs](../05_reference/05_ci-jobs.md) and the end-to-end
   suite on a kind cluster.
2. Tag the commit and push the tag:

   ```bash
   git tag v0.7.0
   git push origin v0.7.0
   ```

3. The workflow builds and publishes the images, packages the chart with the tag as its version
   and app version, pushes it, and creates the GitHub Release with generated notes. A version
   with a suffix, such as `v0.7.0-rc.1`, is marked a pre-release.

## Running a commit before it is tagged

Every commit on `main` has images under its `sha-<short>` tag. To run one, pin the tags in your
values; see [Upgrading](../02_installation/04_upgrading.md).

## The image checks

Before an image is pushed, `hack/image-checks.sh` runs it: each binary must print its version
as an unprivileged user on a read-only filesystem, the native binaries must pass their
self-check against the libraries in the image, and the image must hold no shell and no media
executable. `make docker-selfcheck` runs the same locally.
