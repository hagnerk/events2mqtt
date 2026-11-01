- source_spec: `_bmad-output/specs/spec-config-handling/stories/11-race-test-the-release-gates-and-publish-pre-releases.md`
  summary: Move the release tag classification (full release or pre-release) out of the inline workflow step into a script with a stubbed-gh test run by the gates.
  evidence: The logic in .github/workflows/release.yml is only exercised by a real tag push; the story's gh-stub check was manual and is not kept in the repo (verification-gap review of story 1.11).
- source_spec: `_bmad-output/implementation-artifacts/epic-1-retro-2026-11-01.md`
  summary: Split internal/mqtt/mqtt.go (session options, subscribe, send queue and sender, PUBACK waiters, reconnection and backoff, lifecycle guards) into files or types per responsibility, as its own story after v0.9.0.
  evidence: The file grew from 197 to 642 lines in stories 1.10-1.12, and every adapter finding of the retro re-run sits at a seam between those responsibilities; Kevin kept the split out of story 1.13 (2026-11-01).
