# gittrail

[![CI](https://github.com/CtxtArc/gittrail/actions/workflows/ci.yml/badge.svg)](https://github.com/CtxtArc/gittrail/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/CtxtArc/gittrail)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE.md)

**See what your public Git history says about you, then clean it up.**

Every commit carries a name, an email and a time with its UTC offset. Across a few
hundred public commits, that can reveal an old username, a private address, the region
you live in and roughly when you sleep. Renaming your GitHub account doesn't hide it.

gittrail shows you that trail and helps you remove it.

![gittrail demo listing what a fictional developer's Git history reveals, and what to fix](assets/demo.svg)

Try it on a fictional developer, offline:

```
go install github.com/CtxtArc/gittrail@latest
gittrail demo
```

## Usage

You need Go 1.21+ and Git. `anonymize` also needs
[git-filter-repo](https://github.com/newren/git-filter-repo).

Give it any GitHub username, no sign-in needed. Signing in with `gh auth login` or
`GITHUB_TOKEN` lets you leave the username out to use your own account, raises GitHub's
rate limit, and unlocks `-deep`.

### See a trail

```
gittrail diagnostic username
gittrail diagnostic username -deep
```

`-deep` also looks inside files, current and past, for the old usernames and emails it
found. It is slower and needs a sign-in.

This writes an HTML report with:

- a list of what to fix, and where
- old usernames, linked through GitHub's permanent account ID
- exposed emails and computer names
- your likely region, routine and quiet hours
- every identity, with its repos and commits

Use `-email you@example.com` for an address you are happy to show, and `-also "old name"`
for other names of yours. Save a report with `-json before.json`, then see what changed
later with `-compare before.json`.

Colors and the banner only appear in a terminal. Set `NO_COLOR=1` to turn them off.

### Look for your own words

```
gittrail find-sensitive "my street" -words words.txt
```

Searches files, older versions, commit messages, and author names and emails. Put one
word or sentence per line in `words.txt`, and don't commit that file. Add
`-user username` to search another account, no sign-in needed.

### Clean it up

```
gittrail anonymize -email you@example.com -files
gittrail anonymize -push
```

The first command backs up and rewrites your repos locally. The second one asks about
each repo before pushing. Without `-email`, your GitHub noreply address is used.

- `-files` also replaces old names and emails inside text files
- `-utc` hides your timezone
- `GITTRAIL_BASE=git@github.com:you` before the command uses SSH

**Read this first.** Rewriting history changes every commit hash, breaks links to old
commits and drops signatures. Old local clones must be replaced, or they can bring the
old history back. Keep the `gittrail-fix` folder private: it holds your old history.

## Limits

- Forks, other people's clones and GitHub's cached commits can still show old details.
- Binary files are searched but can't be edited. Remove them with
  `git filter-repo --invert-paths --path <file>`.
- Only public repos are scanned. Issues, pull requests and release files are not.
- Names, emails and dates in Git are self-declared: treat them as clues, not proof.

## Licence

[MIT](LICENSE.md)
