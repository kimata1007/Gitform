# Gitform instructions for AI agents

Create one YAML declaration per managed branch under `.gitform/` (`.yaml` or `.yml`). Keep `.gitform/` locally excluded from Git. Use the schema and states in `docs/architecture.md`.

- Edit code first, then declare only the completed files in `commits[].files` and change that commit from `pending` to `ready`.
- Keep commit IDs stable and unique. Keep commit messages as the intended public Git messages.
- Never edit a commit declaration after Gitform has executed it. Add a later commit instead.
- Push only by setting `push.state: ready`; select an existing remote explicitly.
- Declare a PR only when it is wanted. PR creation requires an explicitly ready push.
- Do not use Gitform declarations for `.gitform/`, symlinks, renames, or unsupported file types.
- Check `gitform validate`, `gitform status`, and `gitform events` for validation and asynchronous results. Do not manually repeat an operation that Gitform reports as unknown; ask a human to inspect the Git or GitHub state.
- Gitform does not undo completed commits, pushes, or PRs when declarations are removed.
