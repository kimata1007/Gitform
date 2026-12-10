# Repository contribution rules

- Keep the project on the latest stable Go release recorded in `go.mod` and use the pinned `toolchain` directive.
- Keep dependencies flowing inward: `domain` has no adapter imports; `application` defines consumer-owned ports; adapters implement those ports; `cmd/gitform` is the composition root.
- Keep reconciliation decisions separate from apply side effects and remote monitoring.
- Do not write to the checked-out worktree or normal Git index. Git commits must use a temporary index, and ref updates must use compare-and-swap.
- Never force-push, infer undeclared operations, retry an uncertain PR create, or reopen a PR unless the declaration changed from `closed` to `open` or `draft`.
- Persist operation intent before external effects, persist planned commit SHAs before ref changes, and propagate every storage error.
- Use contexts for Git/GitHub/process work. Do not log tokens, credential-bearing URLs, or secret contents.
- Keep YAML strict, reject unsafe paths and symlinks, and verify snapshots immediately before updating refs.
- Add tests for new behavior and failure boundaries. Run `gofmt`, `go vet ./...`, `go test -race ./...`, and CGO-disabled builds for Linux and macOS architectures before changing CI claims.
- Keep documentation aligned with the implementation and describe unverified behavior as a limitation.
