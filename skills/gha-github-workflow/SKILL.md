---
name: gha-github-workflow
description: >-
  Use gha (gh-account) for GitHub and Git work that needs its multi-account profiles,
  credentials, repository identity, or GitHub CLI integration. Applies to repository
  workflows, account selection, cloning, pull requests, Actions, API requests, and releases.
---

# gha GitHub workflow

Use `gha` when the task needs this machine's configured GitHub accounts or repository credentials. Check `gha version` and command help if examples here differ from the installed version.

## Choose the account and command

Start by inspecting the repository and available profiles:

```bash
gha current
gha list
gha remote
```

GitHub CLI requests (`gha pr`, `gha api`, `gha gh`) use the active gha credential by default. If no usable active credential is available, delegated `gh` may use its own authentication. Git commands (`gha git`, `gha push`, `gha commit`) use the repository's Git identity and credential helper. SSH remotes authenticate through SSH keys and SSH configuration.

For a one-command account override, put `-a <alias>` before the delegated Git or GitHub CLI command:

```bash
gha -a work pr list --repo owner/repo
gha gh -a work api /user
gha git -a work push origin main
gha -a work push origin main
```

Arguments after the delegated command belong to Git or `gh`. For example, `gha pr list -a work` passes `-a work` to `gh pr list`; it can filter by assignee. Likewise, `gha git commit -a` passes `-a` to Git. The managed clone commands accept `-a` after the repository argument, as in `gha clone owner/repo -a work`.

Use `gha use <alias>` only when the task calls for a persistent account switch. It updates the configured Git identity and HTTPS credential binding, then changes the active OAuth account. The default scope is usually repository-local. `--global` changes global Git identity, while `--update-remote` rewrites the origin owner. Inspect `gha current` after a reported switch warning before dependent work.

`gha auto` may prompt for login or account details. Use it only when an interactive choice is appropriate. For unattended work, resolve the intended account first and pass it explicitly.

## Authentication and hosts

`gha login <alias>` stores a credential in gha's encrypted credential store. `gha auth ...` is delegated to GitHub CLI and acts on GitHub CLI's own authentication state. Use `gha token <alias> --check` to inspect token validity and scopes. Avoid printing or logging raw tokens. Repository access can also depend on organization membership, SSO authorization, and repository permissions.

For Enterprise accounts, select a profile configured for the repository's hostname. gha sets `GH_HOST` and the token variables expected by GitHub CLI:

| Host | Token variables |
| --- | --- |
| `github.com` and hosts ending in `.ghe.com` | `GH_TOKEN`, `GITHUB_TOKEN` |
| Other GitHub Enterprise Server hosts | `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN` |

Check an account's credential and identity with:

```bash
gha token work --check
gha -a work api /user
```

## Clone and repository identity

```bash
gha clone owner/repo
gha clone my-org/private-repo --dir my-project -a work
gha clone git@github.com:my-org/private-repo.git use work
```

The `owner/repo` shorthand follows the selected profile's preferred protocol. An explicit remote URL keeps its protocol. HTTPS cloning needs a stored OAuth credential. SSH cloning uses the local SSH setup and can use a configured profile without an OAuth token.

Without an explicit alias, clone selection considers profiles for the target host and repository owner, the active account, and remaining eligible profiles. If multiple accounts could apply, specify `-a <alias>`. After cloning, gha sets the local Git identity. HTTPS clones also receive a credential helper that reads the selected credential from gha's store. `gha use` refreshes this helper for existing HTTPS remotes, including when the profile prefers SSH.

## Pull requests, issues, and API

Pass `--repo owner/repo` when the current directory does not identify the target repository.

| Task | Command |
| --- | --- |
| List pull requests | `gha -a work pr list --repo owner/repo` |
| Inspect a pull request | `gha -a work pr view 42 --repo owner/repo` |
| View a pull request diff | `gha -a work pr diff 42 --repo owner/repo` |
| Create a draft pull request | `gha -a work pr create --draft --title "Title" --body-file pr-body.md` |
| List issues | `gha -a work issue list --repo owner/repo` |
| Create an issue | `gha -a work issue create --repo owner/repo --title "Title" --body-file issue-body.md` |
| Query REST API | `gha -a work api repos/owner/repo` |
| Query GraphQL API | `gha -a work api graphql -f query='query { viewer { login } }'` |

Write multiline descriptions and comments to UTF-8 files and pass `--body-file` so quoting and newlines remain intact. Use `gha api` for authenticated API calls instead of extracting a token for a custom request.

## Actions and CI

| Task | Command |
| --- | --- |
| Find runs for a commit | `gha -a work run list --repo owner/repo --commit <sha> --limit 5` |
| Inspect a run | `gha -a work run view <id> --repo owner/repo` |
| Read failed logs | `gha -a work run view <id> --repo owner/repo --log-failed` |
| Wait for completion and return its status | `gha -a work run watch <id> --repo owner/repo --exit-status` |
| Rerun failed jobs | `gha -a work run rerun <id> --repo owner/repo --failed` |
| Trigger a workflow | `gha -a work workflow run <file.yml> --repo owner/repo` |

When investigating CI, connect the run to the commit being reviewed, inspect the failed job and step logs, then report the cause and status. Wait for requested runs to finish before reporting completion. Check delegated command exit codes.

## Releases and installation

Before publishing, inspect the repository's release workflow, existing tags, and release state. Choose the version and publishing trigger from that repository's workflow. A tag push may create a release automatically, while other repositories may use manual workflow dispatch or `gh release` commands. Do not create a second release when the workflow already handles it.

For a release the user asked to publish, follow the relevant CI and release runs to completion. Verify the intended commit, published status, expected assets, and published checksums. Check an archive against its checksum before using it, and verify the downloaded binary's version on a supported local platform.

When asked to install locally, use the requested directory, keep a rollback copy of any replaced binary, and verify its checksum, `gha version`, and command resolution. On Windows, writing under `Program Files` may require administrator elevation.
