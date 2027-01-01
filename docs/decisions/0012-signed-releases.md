# 0012 Releases are signed with GitHub artifact attestations

Status: accepted. Replaces "Checksums are not signed" in [0007](0007-release-and-x-mod.md).

## Context

`checksums.txt` comes from the same place as the archives, so it cannot show who published them. The two candidates were GitHub artifact attestations and cosign keyless signing. Both use Sigstore: the release job asks GitHub for an OIDC token, gets a certificate that names the repository, the workflow and the ref, signs, and records the signature in the public Rekor log. There is no key to keep.

| | GitHub attestation | cosign keyless |
|---|---|---|
| Proves | these bytes were signed in a run of this workflow at this ref, with SLSA provenance (commit, run, runner) | the same identity, signature only |
| The user needs | `gh` 2.56 or newer. The packages of Debian and Ubuntu can be older | cosign, a separate download |
| Without a GitHub login | only with `--bundle` and the signature file | yes |
| Release job | one pinned action, one signature file for all five subjects | an installer, then one command and one signature per file and image |
| Multi-arch image | signs the index digest, stored at GitHub | signs the index digest, stored in the registry |
| Validity | the certificate lives 10 minutes, the log proves the signature was made in that time, so it does not expire | the same |

Releases are immutable, so GitHub also signs a record of each one by itself: its tag, its commit and the digests of its files, 0.1.0 included (`gh release verify-asset v0.1.0 FILE`). That shows what was published, not which workflow built it, it leaves out the images, and the command needs a GitHub login. It stays as an extra, not as the answer.

## Decision

The `publish` job runs `actions/attest`, which `actions/attest-build-provenance` only wraps since its version 4. `scripts/release-subjects` lists what is signed: both archives, `checksums.txt` and the index digests of both images. The signature file is a release asset, `hostwatch_<version>.sigstore.json`, so the check needs no login. The same file also passes `cosign verify-blob-attestation`, so choosing this does not lock a user into `gh`.

Only `publish` has `id-token: write` and `attestations: write`, behind the approval of the `release` environment. It signs first, then `scripts/release-publish` checks the signature file with the documented command, and only then pushes anything. A published release cannot be changed, so a missing or unusable signature has to stop it before that. The price is that a release waits when Sigstore is down; running the job again is safe. The archives stay byte for byte reproducible, the signature is a separate file.

The documented command passes `--cert-identity` with the workflow and the tag. With `--repo` alone, `gh` accepts anything that any workflow of the repository signed, including an older release served under a newer name.

`install.sh` does not check the signature: a server has neither tool, and the script comes from the hub, so a hub that can tamper with the download can also remove the check.

## What is not protected

- **A GitHub account that is taken over, or anyone who can push a `v*` tag.** A tag can point to a commit with a changed `release.yml` that signs without the `release` environment. The signature is genuine and the documented command accepts it. The certificate does name the environment (`environment:release` in its token subject), so a signature made outside it can be told apart afterwards, but `gh` has no option that checks it, and whoever holds the whole account can approve too. `scripts/release-version` refuses a tag that is not on `main`, and GitHub has no tag rule for that; the script comes from the tagged commit, so it stops a mistake, not an attacker. GitHub does not let the tag of a published release move or its name be used again, so this needs a new version, and the log keeps a record that cannot be erased.
- **Bad code that was merged.** The signature says where the files were built, not that the source is good.
- **Someone who installs without checking**, which includes every run of `install.sh`.
- **A single platform image.** Only the index digest is signed; the digest of one architecture on its own is refused.

What the check does catch: a release file, mirror or image tag replaced by someone who cannot run a workflow at that tag.

## Consequences

- Releases up to 0.1.0 stay without this signature.
- Verifiers must be current: `gh` 2.55 and older reject even a genuine signature, because Sigstore added a key type to its trust root that they cannot read.
- Signatures are public in Rekor and show the repository, workflow and commit, which are public anyway.
- Binary size: none.
