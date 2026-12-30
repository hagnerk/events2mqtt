# Git workflow

`master` holds the next version. Each ticket, once approved (see [ticket-workflow.md](ticket-workflow.md)), gets its own branch and its own pull request, on which the gates run (see [testing.md](testing.md#continuous-integration)). What changes from one case to another is the starting point of the branch and the target of the pull request:

| Case | The branch starts from | The pull request targets |
|---|---|---|
| A ticket, in general | `master` | `master` |
| One of many small tickets of the same milestone | `master` | `release/<milestone>` |
| A sub-issue | no new branch: the branch of its main ticket | the target of the main ticket |
| A bug or security fix for a supported version | the tag of that version | `release/<fixed version>` |
| A fix for a vulnerability that is not public yet | the tag of the supported version, without any push before the fix is ready (see [below](#a-fix-for-a-vulnerability)) | `release/<fixed version>` |

## Branch names

By default, a working branch is named after its ticket: `#<ticket number>-<short description in snake_case>`. For example, the branch of the ticket 1, "Publish the value of a numeric input into a JSON field of an output", is `#1-add_numeric_input`.

A sub-issue has no branch of its own (see [Sub-issues](#sub-issues)).

The name has to be quoted in a shell, where a word that starts with `#` begins a comment.

## Commit messages

On the branch of a ticket, every commit message starts with the number of the ticket, then a space, a colon and a space: `#<ticket number> : <message>`. GitHub turns the number into a link to the ticket. A commit made for a sub-issue starts with the number of the sub-issue, not with the one of the main ticket.

```sh
git commit -m '#1 : Specify the value outputs.'
```

In the editor opened by `git commit` or `git rebase`, Git takes a line that starts with `#` for a comment and removes it. Give the message with `-m`, or choose another comment character with `git config core.commentChar ';'`.

## A ticket

```sh
git fetch origin
git switch -c '#1-add_numeric_input' origin/master
```

The development commits are made on this branch, as many as needed. The pull request is only opened once the work is considered finished.

Once the pull request is merged into `master`, the branch is deleted.

## Sub-issues

A sub-issue belongs to the branch of its main ticket: its commits are made there, so that a branch, its ticket and the sub-issues of this ticket always go together. For example, if #9 is a sub-issue of #1, the branch `#1-add_numeric_input` holds the commits `#1 : …` and `#9 : …`.

The sub-issues of a ticket are done one after the other, in the order given by their dependencies. The pull request of the branch covers the main ticket and its sub-issues, and lists the ones it contains.

A sub-issue may be added after a pull request of the main ticket was merged into a release branch. The work then resumes on the same branch, once it is up to date with the release branch, and a new pull request is opened:

```sh
git switch '#1-add_numeric_input'
git fetch origin
git merge origin/release/v1.1.0
```

A ticket that has to be reviewed or released separately from the main ticket is not a sub-issue, but a ticket with its own branch.

## Many small tickets of one milestone

When a milestone is made of many small tickets, their pull requests are gathered in a branch named after it, for example `release/v1.1.0`, created from `master`:

```sh
git push origin origin/master:refs/heads/release/v1.1.0
```

1. The branch of each main ticket still starts from `master`, not from the release branch, and its pull request targets `release/v1.1.0`.
2. When the milestone is complete, a last pull request merges `release/v1.1.0` into `master`. GitHub only closes an issue from a `Closes #<number>` mention when the pull request targets the default branch, so these mentions go in this one, one for each ticket of the milestone.
3. The tag `v1.1.0` is pushed on `master`, which publishes the release (see [releases.md](releases.md)), and the release branch is deleted.

## A fix for a supported version

Only the supported versions, listed in [SECURITY.md](../../SECURITY.md#supported-versions), receive fixes: no older minor version is maintained in parallel, even for a security fix.

A bug or security fix must not ship the unfinished work of `master`, so it starts from the version it fixes. For example, for a bug found in `v2.0.0`:

1. Create the release branch of the next patch version from the tag:

   ```sh
   git fetch origin --tags
   git push origin 'v2.0.0^{commit}:refs/heads/release/v2.0.1'
   ```

2. Create the branch of the fix from the same tag, and open its pull request against `release/v2.0.1`:

   ```sh
   git switch -c '#<ticket number>-<description>' v2.0.0
   ```

3. In the release branch, set `version` in the installation example of the README to `v2.0.1` (see [releases.md](releases.md)), for example in the pull request of the fix.

4. Once everything is merged and checked, push the tag `v2.0.1` on the last commit of the release branch, which publishes the release:

   ```sh
   git fetch origin
   git tag v2.0.1 origin/release/v2.0.1
   git push origin v2.0.1
   ```

5. Bring the fix and the new `version` of the README to `master` with their own pull request, for example with `git cherry-pick -x`. Otherwise the bug comes back in the next version, and the README keeps installing the version without the fix. If `master` is not affected by the bug, only the README changes there.
6. Close the tickets by hand, since the release branch is not merged into the default branch.
7. Delete the release branch, after the tag is pushed: the tag is what keeps its commits.

## A fix for a vulnerability

A pushed branch is public at once, even without a pull request. The fix of a vulnerability that is not public yet follows the steps of [A fix for a supported version](#a-fix-for-a-supported-version), with these differences:

1. The ticket is a security advisory (see [ticket-workflow.md](ticket-workflow.md#vulnerabilities)). Its identifier replaces the number of the ticket: the branch is named `GHSA-xxxx-xxxx-xxxx-<short description in snake_case>` and the commit messages start with `GHSA-xxxx-xxxx-xxxx : `.
2. Develop, test and review everything locally, and push nothing before the fix is ready to be released. Run the tests in the development containers (see [testing.md](testing.md)).
3. Push the branch and open the pull request. From then on, the fix is public: merge it as soon as the gates pass, and push the tag right after. Until the advisory is published, nothing that is pushed or written on GitHub explains how to exploit the vulnerability: neither the description of the branch, the commits and their files, nor the pull request.
4. Once the release is published, publish the advisory with the affected versions and the fixed one, then bring the fix to `master`.
