# Releases

Pushing a tag named `v*` starts `.github/workflows/release.yml`. The workflow first runs the gates of `.github/workflows/gates.yml`, and any failure blocks the release: `gofmt`, `go vet` and staticcheck (also with the `integration` tag), the generation of the third-party license notices for the four platforms, the unit and scenario tests (both with `-race`), and `code/test/run-integration-tests.sh` against a Mosquitto broker started with the Docker of the runner. Only then does it build the four archives with `CGO_ENABLED=0` and `-ldflags "-s -w -X main.Version=<tag>"`, and publish them with `checksums.txt` as a GitHub release. Any tag other than a plain `vX.Y.Z`, for example `v0.9.0-rc.1`, is published as a GitHub pre-release. The notes of a full release start with a sentence that links to the support policy, [SECURITY.md](../../SECURITY.md), followed by the notes that GitHub generates.

Each archive holds the binary, `README.md`, `LICENSE` and `THIRD_PARTY_LICENSES`. The last one is not committed: `code/build/third-party-licenses.sh` generates it for the platform of the archive, from the license files of the Go toolchain and of the modules linked into the binary, as found in GOROOT and in the module cache. The script fails when one of them has no license file. Only the files at the root of each module are read: nested license files, and notices that only exist in source comments, are not included. The module list of `code/build/licenses_test.go` is explicit on purpose: a newly linked module fails the test until someone has checked that its license allows this distribution and added it. To see its output, run `./build/third-party-licenses.sh` in `code/`, in the `go` container.

Every full release, patches included, sets `version` in the [installation example of the README](../../README.md#installation) to its own tag, in the commits that the tag will contain. When the release is merged into `master` before being tagged, push the tag right after the merge: until then, the README and the support policy name a version that cannot be downloaded.

## End of support

Only the latest minor version is supported (see [SECURITY.md](../../SECURITY.md)), so the release of a new one, for example `v2.0.0` after `1.0.x`, ends the support of the previous one.

Before pushing the tag of the new version, make these changes in the commits that the tag will contain, so that they reach `master` with the release:

1. In the table of [SECURITY.md](../../SECURITY.md#supported-versions), add the new version as "Supported" and mark the previous one "Not supported".
2. In the [installation example of the README](../../README.md#installation), set `version` to the new release.

Once the new release is published, put a notice at the top of the notes of the last release of the old version, which `gh release list` shows. Keep the existing notes below it. For example, when `v2.0.0` replaces `1.0.x`, whose last release is `v1.0.0`:

```sh
{
  printf '%s\n\n' '**Version 1.0.x is no longer supported.** Upgrade to [v2.0.0](https://github.com/hagnerk/events2mqtt/releases/tag/v2.0.0). Version 2 refuses a v1 configuration: see [Converting a v1 configuration](https://github.com/hagnerk/events2mqtt/blob/master/docs/functional/configuration.md#converting-a-v1-configuration). See the [support policy](https://github.com/hagnerk/events2mqtt/blob/master/SECURITY.md).'
  gh release view v1.0.0 --json body --jq .body
} > notes.md &&
gh release edit v1.0.0 --notes-file notes.md &&
rm notes.md
```

Whenever the new version is breaking, the notice links to the instructions to upgrade, as above.

Do not delete the old releases, and do not turn them into pre-releases: this would break or hide existing downloads.
