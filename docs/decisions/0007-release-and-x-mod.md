# 0007 Releases from a few shell scripts, and golang.org/x/mod for versions

Status: accepted.

## Context

A tag has to produce two archives and `checksums.txt` with the names `install.sh` downloads, two multi-arch images from the same binaries, and a GitHub release, and the whole path has to be runnable without publishing anything. The first release is `v0.1.0-alpha.1`, and Go's `go/version` drops everything after `-`, so it cannot tell `0.1.0-alpha.1` from `0.1.0-alpha.2` or from `0.1.0`.

## Decision

The release is `make build-all`, `tar`, `sha256sum`, `docker buildx`, `skopeo` and `gh release create`, in `scripts/release-*` and `.github/workflows/release.yml`. GoReleaser is not used: it would add a tool to pin, its own configuration language and its own idea of the build, next to `make build-all`, which `make check` already runs. It would not remove the parts that are specific to this project, namely the tag and branch check, the CI gate and the checks of the archives and images.

One `deploy/docker/Dockerfile` has the targets `hub` and `agent`. Built from a checkout it compiles the binary; a release replaces that stage with `--build-context bin=dist`, so the images carry the bytes of the archives.

The images are built once, in the `build` job, into two OCI archives. `smoke` loads those files into Docker and tests them, and `publish` copies the same files to the registry with `skopeo copy --all --preserve-digests`. `publish` therefore builds nothing and runs no image from a public registry while it holds a token that can write.

`golang.org/x/mod/semver` (BSD-3-Clause) compares versions. It was already in the module graph through the `tool` directives. It replaces `go/version`.

`scripts/release-notices` collects the license of Go, of the two fonts, of the Lucide icons the UI copies and of every module that `go version -m` lists in the built binaries into `THIRD_PARTY_LICENSES`, which the archives and the images carry. A module without a license file stops the build.

Binary size: less than 0.1 MiB, both builds stay near 14 MiB.

## Consequences

- Publishing needs `contents: write` and `packages: write`, given to the last job only. That job runs in the `release` environment, so the owner can require an approval for each publication.
- A release needs a `## X.Y.Z` heading in `CHANGELOG.md`, which becomes the release notes, and the same version in `README.md` and `deploy/docker/compose.hub.yaml`, which a test checks.
- The first push of each image creates a private package on GitHub. The owner makes both packages public once, and turns on immutable releases before the first tag.
- Checksums are not signed. [0012](0012-signed-releases.md) changes this.
