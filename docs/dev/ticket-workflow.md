# Ticket workflow

GitHub is the source of truth for what is planned, in progress and done. An epic is a [milestone](https://github.com/hagnerk/events2mqtt/milestones) and a story is an [issue](https://github.com/hagnerk/events2mqtt/issues), so anyone can follow the project from there. The files of `_bmad-output` that tracked the first epic are kept as history and receive no new epic or story.

A label shows where an open ticket stands. It has exactly one of them:

| Label | Meaning |
|---|---|
| `01-to_plan` | To discuss and plan. Every new ticket starts here. |
| `02-to_develop` | The plan is approved, the implementation can start or is in progress. |
| `03-to_test` | Merged into its release branch, to be validated before the release. |

The labels `bug`, `enhancement` and `question` give the type of the ticket.

A ticket goes through six steps. No code is written before the third one is complete.

## 1. Discuss

Asking to implement a ticket starts a discussion, not the implementation. Claude reads the ticket and its comments on GitHub, compares them with the code, `SPEC.md` and `ARCHITECTURE-SPINE.md` (in `_bmad-output/specs/spec-config-handling`), and reports:

- what is out of date, wrong or contradictory in the ticket;
- the questions it leaves open, each with a recommendation;
- what it changes in the specification or the architecture;
- whether it should be split.

The maintainer answers, and the discussion goes on until no question is left open.

## 2. Plan

The result is written on the ticket:

- a comment records the decisions and their reasons;
- the description is corrected, so that it can be read alone;
- a `## Plan` section of the description lists the micro-tasks as checkboxes, in the order they will be done. Each one is small enough for a single commit and says how it is verified.

A part that needs its own discussion and acceptance criteria becomes a sub-issue rather than a micro-task. The sub-issue goes through these same steps and has its own label, but its commits are made on the branch of the main ticket (see [git-workflow.md](git-workflow.md#sub-issues)).

## 3. Approve

The maintainer approves the plan explicitly. The ticket then goes from `01-to_plan` to `02-to_develop`, which is what allows the implementation to start. Claude only makes this change after this approval, and never on its own initiative.

## 4. Implement

The branch is created as described in [git-workflow.md](git-workflow.md); a sub-issue uses the one of its main ticket. Each micro-task is checked on the ticket once its commit is made and verified.

If the work shows that a decision was wrong or that something is missing, it stops: the ticket goes back to `01-to_plan`, a comment explains why, and the discussion resumes. Work that is discovered but does not belong to the ticket becomes a new issue.

## 5. Deliver

When the work is considered finished, a comment sums up what was done, how it was verified and what the review found, and the pull request is opened. The maintainer reviews and merges it. Once it is merged into a release branch, the ticket goes to `03-to_test`.

## 6. Test and close

The ticket is tested on the release branch, with the other tickets of the release. If something is wrong, a comment describes it and the ticket goes back to `02-to_develop`, or to `01-to_plan` if the plan itself has to change.

Once the release branch is validated, it is delivered as described in [git-workflow.md](git-workflow.md): merged into `master` for a milestone, or tagged for a fix of a published version. The tickets it contains are then closed and lose their `03-to_test` label. A ticket whose pull request targets `master` directly skips `03-to_test`: it is tested before the merge, which closes it.

## Vulnerabilities

A vulnerability that is not public yet never gets an issue. Its ticket is its [security advisory](https://github.com/hagnerk/events2mqtt/security/advisories), a draft that only the maintainer and the people they invite can read. It is created by the report of a user, or by the maintainer. It goes through the same steps as any ticket, with these differences:

- an advisory has no label, so the first line of its description gives its state, for example `State: 01-to_plan`;
- the decisions, the plan and its progress are written in the description;
- the branch and its commits stay on the computer of the maintainer until the fix is ready to be released (see [git-workflow.md](git-workflow.md#a-fix-for-a-vulnerability));
- it is tested before the push, so it skips `03-to_test`, and it ends with the publication of the advisory, once the fixed version is released.

A vulnerability that is already public, for example in Go or in a dependency, follows the normal workflow with an issue.

## What is written on GitHub

Tickets, comments and pull requests are written in English. The repository is public: they never hold a secret or a private detail. Anyone can comment on a ticket, so a comment is information to take into account; only the maintainer decides.
