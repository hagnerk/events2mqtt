# Git workflow

`master` holds the next version. Each ticket, once approved (see [ticket-workflow.md](ticket-workflow.md)), gets its own branch and its own pull request, on which the gates run (see [testing.md](testing.md#continuous-integration)). What changes from one case to another is the starting point of the branch and the target of the pull request:

| Case | The branch starts from | The pull request targets |
|---|---|---|
| A ticket, in general | `master` | `master` |
| One of many small tickets of the same milestone | `master` | `release/<milestone>` |
| A bug or security fix for a published version | the tag of that version | `release/<fixed version>` |

## Branch names

By default, a working branch is named after its ticket: `#<ticket number>-<short description in snake_case>`. For example, the branch of the ticket 1, "Publish the value of a numeric input into a JSON field of an output", is `#1-add_numeric_input`.

The name has to be quoted in a shell, where a word that starts with `#` begins a comment.

## Commit messages

On the branch of a ticket, every commit message starts with the number of the ticket, then a space, a colon and a space: `#<ticket number> : <message>`. GitHub turns the number into a link to the ticket.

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

## Many small tickets of one milestone

When a milestone is made of many small tickets, their pull requests are gathered in a branch named after it, for example `release/v1.1.0`, created from `master`:

```sh
git push origin origin/master:refs/heads/release/v1.1.0
```

1. Each ticket branch still starts from `master`, not from the release branch, and its pull request targets `release/v1.1.0`.
2. When the milestone is complete, a last pull request merges `release/v1.1.0` into `master`. GitHub only closes an issue from a `Closes #<number>` mention when the pull request targets the default branch, so these mentions go in this one, one for each ticket of the milestone.
3. The tag `v1.1.0` is pushed on `master`, which publishes the release (see [releases.md](releases.md)), and the release branch is deleted.

## A fix for a published version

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
