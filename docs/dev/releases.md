# Releases

Pushing a tag named `v*` starts `.github/workflows/release.yml`. The workflow first runs the gates of `.github/workflows/gates.yml`, and any failure blocks the release: `gofmt`, `go vet` and staticcheck (also with the `integration` tag), the generation of the third-party license notices for the four platforms, the unit and scenario tests (both with `-race`), and `code/test/run-integration-tests.sh` against a Mosquitto broker started with the Docker of the runner. It then [checks the code for known vulnerabilities](#known-vulnerabilities), which also blocks the release. Only then does it build the four archives with `CGO_ENABLED=0` and `-ldflags "-s -w -X main.Version=<tag>"`, and publish them with `checksums.txt` as a GitHub release. Any tag other than a plain `vX.Y.Z`, for example `v0.9.0-rc.1`, is published as a GitHub pre-release. The notes of a full release start with a sentence that links to the support policy, [SECURITY.md](../../SECURITY.md), followed by the notes that GitHub generates.

Each archive holds the binary, `README.md`, `LICENSE` and `THIRD_PARTY_LICENSES`. The last one is not committed: `code/build/third-party-licenses.sh` generates it for the platform of the archive, from the license files of the Go toolchain and of the modules linked into the binary, as found in GOROOT and in the module cache. The script fails when one of them has no license file. Only the files at the root of each module are read: nested license files, and notices that only exist in source comments, are not included. The module list of `code/build/licenses_test.go` is explicit on purpose: a newly linked module fails the test until someone has checked that its license allows this distribution and added it. To see its output, run `./build/third-party-licenses.sh` in `code/`, in the `go` container.

Every full release, patches included, sets `version` in the [installation example of the README](../../README.md#installation) to its own tag, in the commits that the tag will contain. When the release is merged into `master` before being tagged, push the tag right after the merge: until then, the README and the support policy name a version that cannot be downloaded.

## The version of Go

The `toolchain` line of `code/go.mod` is the only place where the version of Go is set. The gates, the release, the scan of a branch and the `go` development container (see [setup.md](setup.md#the-version-of-go)) follow it, so raising this line is enough. The gates and the scan fail without it. The `go` line of the same file is something else: the minimum version that the code requires.

## Known vulnerabilities

`code/build/scan-vulnerabilities.sh` runs `govulncheck`, the scanner of the Go team, on the source of the program for the four released platforms, with the Go version of the build (see [The version of Go](#the-version-of-go)). It only reports the vulnerabilities that the code can reach. The source is scanned rather than the binaries: these are stripped, so `govulncheck` cannot tell which of their functions are vulnerable and reports far more. It needs the network. It exits with 0 when nothing is found, 3 when something is, and 1 when the scan itself fails, which says nothing about the code.

It runs:

- **on every tag**, in the `vulnerabilities` job of the release workflow. A tag whose code has a known reachable vulnerability publishes nothing, and the log of the job names it. Pull requests are not checked;
- **every day**, in `.github/workflows/vulncheck.yml`, on the latest full release, with the Go version read from its published binaries.

When the daily scan itself fails, the run is red, no issue is opened, and GitHub notifies the last person who edited the schedule. The version of `govulncheck` is pinned in the scan script and has to be raised by hand.

### Before pushing a tag

Run the scan on the commit to be tagged, from the `claude` container:

```sh
ssh root@go 'cd /workspace/code && sh build/scan-vulnerabilities.sh'
```

The same check can be run on GitHub for any branch, without opening any issue: the run fails when something is found.

```sh
gh workflow run vulncheck.yml -f ref=release/v2.0.1
```

When a tag is refused, update what the log names on the branch of the release, with its own ticket, then tag the new commit. When no version fixes a vulnerability, releases stay blocked until the code no longer reaches it or the maintainer decides otherwise in a ticket. Delete the refused tag first if its name is to be used again (`git push origin :refs/tags/<tag>`, then `git tag -d <tag>`).

### When a release is affected

The daily scan reports in one issue per minor version, "Update X.Y.x to fix known vulnerabilities", labelled `01-to_plan`. It lists the release and, for each vulnerability, the module or standard library package and the version that fixes it. A change of the findings updates the list and adds a comment. The scan rewrites only its section of the description, so write the plan outside of it. Do not change the title of the issue: the scan recognises it by its title.

1. Plan the issue as any ticket (see [ticket-workflow.md](ticket-workflow.md)).
2. Ship the fix as a patch release, following [A fix for a supported version](git-workflow.md#a-fix-for-a-supported-version). A vulnerability of the standard library is fixed by raising [the version of Go](#the-version-of-go), one of a module by updating it in `code/go.mod`.
3. Close the issue once the release is published.

Closing the issue tells the scan that its vulnerabilities are dealt with: they are not reported again for the release that the issue names. They are for a later release that is still affected, and any other vulnerability opens a new issue. Only the issues opened by the workflow are taken into account.

### The reminder

GitHub disables the scheduled workflows of a public repository after 60 days without activity. When the last commit on `master` is older than 45 days, the daily run therefore opens an issue, once for this commit. Any commit on `master` answers it. A workflow that was disabled is enabled again from the Actions tab, or with `gh workflow enable vulncheck.yml`.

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
