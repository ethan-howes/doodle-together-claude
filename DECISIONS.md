# Decisions log

Judgment calls I made while building autonomously, with the reasoning, so they can be reviewed later.

## Tooling / workflow
- **Module path** is `doodle-together` (not a `github.com/...` path), because I don't know the GitHub remote. Change it with `go mod edit -module` if the project gets published.
- **Lint** is `go vet` + `gofmt -l`, because no third-party linter (golangci-lint/staticcheck) is installed and I didn't want to add tooling without asking.
- **verify/review/docs agents:** the user's agents in `~/.claude/agents/` (`verify.md`, `review.md`, `docs.md`) don't load in this session (`Agent type 'verify' not found`). Their frontmatter has no `name:` field, which is the likely cause. Stand-ins:
  - verify = I run `make verify` (build + go vet + gofmt + `go test -race`) and paste the output.
  - review = a `general-purpose` subagent (Sonnet) given the exact `review.md` instructions.
  - docs = I write doc comments myself as I go. A separate pass for a haiku-sized job didn't seem worth it.
  Fix: add `name: verify` (etc.) to each file's frontmatter.
