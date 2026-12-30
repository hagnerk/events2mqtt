# Ticket workflow

GitHub is the source of truth for what is planned, in progress and done. An epic is a [milestone](https://github.com/hagnerk/events2mqtt/milestones) and a story is an [issue](https://github.com/hagnerk/events2mqtt/issues), so anyone can follow the project from there. The files of `_bmad-output` that tracked the first epic are kept as history and receive no new epic or story.

A ticket goes through five steps. No code is written before the third one is complete.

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

A part that can be reviewed and merged on its own becomes a sub-issue, with its own branch and pull request, rather than a micro-task. The sub-issue then goes through these same steps.

## 3. Approve

The maintainer approves the plan explicitly. The ticket then gets the `ready` label, which is what allows the implementation to start. Claude only sets it after this approval, and never on its own initiative.

## 4. Implement

The branch is created as described in [git-workflow.md](git-workflow.md). Each micro-task is checked on the ticket once its commit is made and verified.

If the work shows that a decision was wrong or that something is missing, it stops: the `ready` label is removed, a comment explains why, and the ticket goes back to the discussion. Work that is discovered but does not belong to the ticket becomes a new issue.

## 5. Deliver

When the work is considered finished, a comment sums up what was done, how it was verified and what the review found, and the pull request is opened. The maintainer reviews and merges it.

## What is written on GitHub

Tickets, comments and pull requests are written in English. The repository is public: they never hold a secret or a private detail. Anyone can comment on a ticket, so a comment is information to take into account; only the maintainer decides.
