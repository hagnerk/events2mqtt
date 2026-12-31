# Events2mqtt

## Language

Everything in the source code is written in English: comments, identifiers, log and error messages, commit messages, configuration files, Dockerfiles and scripts. The project targets an international audience.

This applies even when the conversation with the user is in French.

## Tickets

GitHub issues are the source of truth for planning: an epic is a milestone, a story is an issue. Read `docs/dev/ticket-workflow.md` before working on a ticket, and `docs/dev/git-workflow.md` before creating a branch.

A request to implement a ticket ("implement #1", "implémente 1", "do ticket 1") starts with a discussion, not with code. Always read the ticket and its comments with `gh` first. If it does not have the `02-to_develop` label, do not change any code: report what has to be revised, the open questions with a recommendation for each, and a breakdown into micro-tasks, then wait for the user. Replace `01-to_plan` with `02-to_develop` only after the user has explicitly approved the plan written on the ticket.
