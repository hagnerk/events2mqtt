- source_spec: `_bmad-output/specs/spec-config-handling/stories/11-race-test-the-release-gates-and-publish-pre-releases.md`
  summary: Move the release tag classification (full release or pre-release) out of the inline workflow step into a script with a stubbed-gh test run by the gates.
  evidence: The logic in .github/workflows/release.yml is only exercised by a real tag push; the story's gh-stub check was manual and is not kept in the repo (verification-gap review of story 1.11).
