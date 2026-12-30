# Git workflow

`master` holds the next version. Each ticket, once approved (see [ticket-workflow.md](ticket-workflow.md)), gets its own branch and its own pull request, on which the gates run (see [testing.md](testing.md#continuous-integration)). What changes from one case to another is the starting point of the branch and the target of the pull request:

| Case | The branch starts from | The pull request targets |
|---|---|---|
| A ticket, in general | `master` | `master` |
| One of many small tickets of the same milestone | `master` | `release/<milestone>` |
| A sub-issue | no new branch: the branch of its main ticket | the target of the main ticket |
| A bug or security fix for a supported version | the tag of that version | `release/<fixed version>` |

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

## A fix for a published version

Only the supported versions, listed in [SECURITY.md](../../SECURITY.md#supported-versions), receive fixes: no older minor version is maintained in parallel, even for a security fix.

A bug or security fix must not ship the unfinished work of `master`, so it starts from the version it fixes. For example, for a bug found in `v1.0.8`:

1. Create the release branch of the next patch version from the tag:

   ```sh
   git fetch origin --tags
   git push origin 'v1.0.8^{commit}:refs/heads/release/v1.0.9'
   ```

2. Create the branch of the fix from the same tag, and open its pull request against `release/v1.0.9`:

   ```sh
   git switch -c '#<ticket number>-<description>' v1.0.8
   ```

3. Once everything is merged and checked, push the tag `v1.0.9` on the last commit of the release branch, which publishes the release:

   ```sh
   git fetch origin
   git tag v1.0.9 origin/release/v1.0.9
   git push origin v1.0.9
   ```

4. Bring the fix to `master` with its own pull request, for example with `git cherry-pick -x`, unless `master` is not affected. Otherwise the bug comes back in the next version.
5. Close the tickets by hand, since the release branch is not merged into the default branch.
6. Delete the release branch, after the tag is pushed: the tag is what keeps its commits.

The gates of a pull request are read from its own branches. `v1.0.0` was published before `gates.yml` existed, so a fix that starts from it has to bring this file along to be checked before the tag is pushed.
