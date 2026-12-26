package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

var (
	ghNoreply = regexp.MustCompile(`(?i)^(?:(\d+)\+)?(.+)@users\.noreply\.github\.com$`)
	emailRe   = regexp.MustCompile(`(?i)^[^@\s]+@[a-z0-9-]+(\.[a-z0-9-]+)*\.[a-z]{2,}$`)
	localHost = regexp.MustCompile(`(?i)\.(local|lan|home|internal|localdomain|corp)$`)
	generic   = map[string]bool{"root": true, "user": true, "admin": true, "ubuntu": true, "debian": true, "arch": true, "test": true, "git": true, "github": true, "your name": true, "unknown": true}
)

func sigKey(s Sig) string { return s.Name + "\x00" + strings.ToLower(s.Email) }

func isBot(s Sig) bool {
	return strings.HasSuffix(s.Name, "[bot]") || strings.Contains(s.Email, "[bot]@") || strings.EqualFold(s.Email, githubBot)
}

// realEmail is a deliverable-looking address, not a noreply, placeholder or hostname.
func realEmail(e string) bool {
	e = strings.ToLower(e)
	return emailRe.MatchString(e) && !isNoreply(e) && !localHost.MatchString(e) &&
		!strings.HasSuffix(e, "@example.com") && !strings.HasSuffix(e, "@example.org")
}

func emailStatus(e string) string {
	switch {
	case isNoreply(e):
		return "hidden"
	case realEmail(e):
		return "exposed"
	case strings.Contains(e, "@") && !strings.HasSuffix(e, "@example.com") && !strings.HasSuffix(e, "@example.org"):
		return "machine name"
	}
	return "placeholder"
}

// linkIdentities finds every identity of the scanned user and says why it matched.
// GitHub noreply addresses hold a permanent account ID that survives renames, so
// old usernames are proven by ID. Names and emails seen with them are then followed.
// A noreply address with another account's ID is never matched.
func linkIdentities(u User, commits []Commit) map[string]string {
	names, emails := map[string]bool{}, map[string]bool{}
	addName := func(n string) {
		n = strings.ToLower(strings.TrimSpace(n))
		if len(n) >= 3 && !generic[n] {
			names[n] = true
		}
	}
	addEmail := func(e string) {
		if realEmail(e) {
			emails[strings.ToLower(e)] = true
		}
	}
	names[strings.ToLower(u.Login)] = true // GitHub usernames can be very short
	addName(u.Name)
	addEmail(u.Email)
	addEmail(u.Public)
	for _, d := range u.Declared {
		if strings.Contains(d, "@") {
			emails[strings.ToLower(d)] = true
		} else {
			addName(d)
		}
	}
	id := strconv.FormatInt(u.ID, 10)
	reason := func(s Sig) string {
		if isBot(s) {
			return ""
		}
		if m := ghNoreply.FindStringSubmatch(s.Email); m != nil {
			if m[1] != "" && u.ID != 0 {
				if m[1] == id {
					return "same account ID"
				}
				return ""
			}
			if strings.EqualFold(m[2], u.Login) {
				return "GitHub username"
			}
		}
		if emails[strings.ToLower(s.Email)] {
			return "same email"
		}
		name := strings.ToLower(strings.TrimSpace(s.Name))
		base, _, _ := strings.Cut(name, "@") // user@host
		if names[name] || names[base] {
			return "same name"
		}
		return ""
	}
	sigs := map[string]Sig{}
	for _, c := range commits {
		sigs[sigKey(c.Author)] = c.Author
		sigs[sigKey(c.Committer)] = c.Committer
	}
	matched := map[string]string{}
	for changed := true; changed; {
		changed = false
		for _, k := range sortedKeys(sigs) {
			if matched[k] != "" {
				continue
			}
			s := sigs[k]
			why := reason(s)
			if why == "" {
				continue
			}
			matched[k], changed = why, true
			addName(s.Name)
			addEmail(s.Email)
			if m := ghNoreply.FindStringSubmatch(s.Email); m != nil {
				addName(m[2])
			}
		}
	}
	return matched
}

// oldLogins lists previous usernames proven by the account ID.
func oldLogins(u User, matched map[string]string) []string {
	old := map[string]bool{}
	for k := range matched {
		_, email, _ := strings.Cut(k, "\x00")
		m := ghNoreply.FindStringSubmatch(email)
		if m != nil && u.ID != 0 && m[1] == strconv.FormatInt(u.ID, 10) && !strings.EqualFold(m[2], u.Login) {
			old[m[2]] = true
		}
	}
	return sortedKeys(old)
}

var zones = []struct{ tz, label string }{
	{"Europe/Paris", "Central Europe"}, {"Europe/London", "the UK, Ireland or Portugal"},
	{"Europe/Helsinki", "Eastern Europe"}, {"America/New_York", "US/Canada Eastern"},
	{"America/Chicago", "US/Canada Central"}, {"America/Denver", "US/Canada Mountain"},
	{"America/Los_Angeles", "US/Canada Pacific"}, {"Australia/Sydney", "eastern Australia"},
}

// zoneFinding checks whether offset changes follow a region's summer time.
func zoneFinding(times []time.Time) string {
	offsets := map[string]bool{}
	for _, t := range times {
		offsets["UTC"+t.Format("-07:00")] = true
	}
	list := sortedKeys(offsets)
	if len(list) == 0 {
		return ""
	}
	if len(list) == 1 {
		return fmt.Sprintf("Every commit uses %s, which narrows down a region.", list[0])
	}
	best, label := 0, ""
	for _, z := range zones {
		loc, err := time.LoadLocation(z.tz)
		if err != nil {
			continue
		}
		n := 0
		for _, t := range times {
			_, have := t.Zone()
			if _, want := t.In(loc).Zone(); have == want {
				n++
			}
		}
		if n > best {
			best, label = n, z.label
		}
	}
	switch {
	case best == len(times):
		return fmt.Sprintf("Clock changes follow summer time in %s, a strong hint at the region.", label)
	case best*10 >= len(times)*7:
		return fmt.Sprintf("%d of %d commits fit the clock of %s. The other %d may be travel, web edits or a machine set to another timezone.", best, len(times), label, len(times)-best)
	}
	return fmt.Sprintf("%d UTC offsets appear (%s), which can suggest travel or a move.", len(list), strings.Join(list, ", "))
}

func routineFindings(times []time.Time) []string {
	if len(times) < 20 {
		return nil
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	var days [7]int
	var gap time.Duration
	var from, to time.Time
	for i, t := range times {
		days[t.Weekday()]++
		if i > 0 && t.Sub(times[i-1]) > gap {
			gap, from, to = t.Sub(times[i-1]), times[i-1], t
		}
	}
	top := 0
	for d := range days {
		if days[d] > days[top] {
			top = d
		}
	}
	return []string{
		fmt.Sprintf("Busiest day: %s, with %d%% of commits.", time.Weekday(top), days[top]*100/len(times)),
		fmt.Sprintf("Longest silence: %d days, %s to %s.", int(gap.Hours()/24), from.Format("2006-01-02"), to.Format("2006-01-02")),
	}
}

type Leak struct {
	Kind, Value, Repo string
	Commits           int
}

var leakRes = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"home folder", regexp.MustCompile(`(?:/home/|/Users/|[A-Za-z]:\\Users\\)[A-Za-z0-9._-]+`)},
	{"internal address", regexp.MustCompile(`https?://(?:10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+|[A-Za-z0-9.-]+\.(?:local|lan|internal|corp))\b`)},
	{"ticket", regexp.MustCompile(`\b[A-Z][A-Z]{1,9}-\d{1,6}\b`)},
}
var notTicket = regexp.MustCompile(`^(CVE|CWE|UTF|SHA|ISO|RFC|AES|RSA|MD|GPL|LGPL|AGPL|BSD|X|CP|UTC|GMT|GHSA|TE)-`)

func addLeaks(m map[string]*Leak, repo, msg string) {
	done := map[string]bool{}
	for _, l := range leakRes {
		for _, v := range l.re.FindAllString(msg, -1) {
			k := l.kind + "\x00" + v + "\x00" + repo
			if done[k] || (l.kind == "ticket" && notTicket.MatchString(v)) {
				continue
			}
			done[k] = true
			if m[k] == nil {
				m[k] = &Leak{Kind: l.kind, Value: v, Repo: repo}
			}
			m[k].Commits++
		}
	}
}

func exposedSet(r *Report) map[string]bool {
	out := map[string]bool{}
	for _, id := range r.Identities {
		if id.Exposed {
			out[id.Email] = true
		}
	}
	return out
}

// compareReports describes what changed since an earlier -json report.
func compareReports(old, now *Report) []string {
	a, b := exposedSet(old), exposedSet(now)
	var out []string
	for _, e := range sortedKeys(a) {
		if !b[e] {
			out = append(out, "Fixed: "+e+" is no longer exposed")
		}
	}
	for _, e := range sortedKeys(b) {
		if !a[e] {
			out = append(out, "New: "+e+" is now exposed")
		}
	}
	return append(out,
		fmt.Sprintf("Identities: %d before, %d now", len(old.Identities), len(now.Identities)),
		fmt.Sprintf("Message leaks: %d before, %d now", len(old.Leaks), len(now.Leaks)))
}

func loadReport(path string) (*Report, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r := &Report{}
	return r, json.Unmarshal(b, r)
}

const hook = `#!/bin/sh
# Refuse commits made with any address other than the chosen one.
want='%s'
for who in GIT_AUTHOR_IDENT GIT_COMMITTER_IDENT; do
  case "$(git var $who)" in
    *"<$want>"*) ;;
    *) echo "gittrail: $who does not use $want. Commit blocked." >&2; exit 1 ;;
  esac
done
`

const rewrite = `#!/bin/sh
# Rewrites old names and emails in every affected repo.
#   sh rewrite.sh         back up and rewrite locally, nothing is pushed
#   sh rewrite.sh --push  force-push the rewritten repos, asking for each one
set -eu
kit=$(cd "$(dirname "$0")" && pwd)
base=${GITTRAIL_BASE:-https://github.com/%s}
repos='%s'
work="$kit/work"; backup="$kit/backup"
refs() { git ls-remote --heads --tags "$1" | sort; }

if [ "${1:-}" = "--push" ]; then
  for r in $repos; do
    [ -d "$work/$r" ] || { echo "$r: run without --push first"; continue; }
    printf 'Force-push %%s? This replaces its history on GitHub. [y/N] ' "$r"
    read -r answer || answer=n
    [ "$answer" = y ] || { echo "  skipped"; continue; }
    # Anything pushed since the backup, by you or a bot, would be lost.
    if ! now=$(refs "$base/$r") || [ "$now" != "$(refs "$backup/$r.git")" ]; then
      echo "  STOPPED: $r changed on GitHub since the backup, was already pushed, or can't be read."
      echo "  To redo it: rm -rf '$work/$r' '$backup/$r.git' && sh '$kit/rewrite.sh'"
      continue
    fi
    git -C "$work/$r" remote get-url origin >/dev/null 2>&1 ||
      git -C "$work/$r" remote add origin "$base/$r"
    if git -C "$work/$r" push --force origin --all && git -C "$work/$r" push --force origin --tags; then
      echo "  $r: pushed"
    else
      echo "  $r: PUSH FAILED, see the message above"
    fi
  done
  exit 0
fi

git filter-repo --version >/dev/null 2>&1 || { echo "Install git-filter-repo first."; exit 1; }
mkdir -p "$work" "$backup"
for r in $repos; do
  if [ -e "$work/$r" ] || [ -e "$backup/$r.git" ]; then
    echo "$r: already done, skipped"; continue
  fi
  git clone --quiet --mirror "$base/$r" "$backup/$r.git"
  git clone --quiet "$base/$r" "$work/$r"
  git -C "$work/$r" filter-repo --quiet --mailmap "$kit/mailmap.txt"%s
  echo "== $r, identities now:"
  git -C "$work/$r" log --all --format='%%an <%%ae>%%n%%cn <%%ce>' | sort | uniq -c
  if [ -s "$kit/traces.txt" ] && git -C "$work/$r" grep -q -I -i -F -f "$kit/traces.txt"; then
    echo "   old details still inside these files:"
    git -C "$work/$r" grep -I -i -l -F -f "$kit/traces.txt" | sed 's/^/     /'
  fi
done
echo "Nothing was pushed. Check the lists above first."
`

// messageRules lists replacements for old names, addresses and private details
// inside commit messages, in git-filter-repo's format.
func messageRules(u User, r *Report, address string) string {
	var sb strings.Builder
	word := func(old, new string) {
		if old != "" && !strings.EqualFold(old, new) {
			fmt.Fprintf(&sb, "regex:(?i)(?<![\\w.+-])%s(?![\\w-])==>%s\n", regexp.QuoteMeta(old), new)
		}
	}
	done := map[string]bool{}
	for _, id := range r.Identities {
		if !done[id.Email] && id.Status != "placeholder" && strings.Contains(id.Email, "@") {
			done[id.Email] = true
			word(id.Email, address)
		}
	}
	for _, id := range r.Identities {
		if !done[id.Name] && emailStatus(id.Name) == "machine name" {
			done[id.Name] = true
			word(id.Name, u.Login)
		}
	}
	for _, old := range r.OldLogins {
		word(old, u.Login)
	}
	for _, l := range r.Leaks {
		k := l.Kind + l.Value
		if done[k] {
			continue
		}
		done[k] = true
		switch l.Kind {
		case "home folder":
			fmt.Fprintf(&sb, "literal:%s==>/home/user\n", l.Value)
		case "internal address":
			fmt.Fprintf(&sb, "literal:%s==>http://internal.example\n", l.Value)
		}
	}
	return sb.String()
}

// writeFixKit writes a mailmap folding every identity into one, a hook, and a
// script that rewrites the affected repos. The address is u.Public, or the
// account's noreply address if none was chosen.
func writeFixKit(dir string, u User, r *Report, utc, files bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	address := u.Public
	if address == "" {
		address = u.Login + "@users.noreply.github.com"
		if u.ID != 0 {
			address = fmt.Sprintf("%d+%s", u.ID, address)
		}
	}
	var mm strings.Builder
	affected := map[string]bool{}
	for _, id := range r.Identities {
		if id.Name == u.Login && strings.EqualFold(id.Email, address) {
			continue
		}
		fmt.Fprintf(&mm, "%s <%s> %s <%s>\n", u.Login, address, id.Name, id.Email)
		for repo := range id.repoSet {
			affected[repo] = true
		}
	}
	settings := `In GitHub's email settings, keep your address private and block pushes that
   expose it.`
	if u.Public != "" {
		settings = `In GitHub's email settings, add and verify ` + address + ` so commits
   count as yours. If "Block command line pushes that expose my email" is on,
   GitHub may reject this address, so turn it off before pushing.`
	}
	steps := fmt.Sprintf(`1. %s

2. Use this identity from now on:
   git config --global user.name "%s"
   git config --global user.email "%s"

3. Block mistakes, in each repo:
   cp pre-commit /path/to/repo/.git/hooks/pre-commit
   chmod +x /path/to/repo/.git/hooks/pre-commit

4. Check the rewritten repos in the work folder, then push:
   gittrail anonymize -push
   Afterwards, delete your old local clones and clone again. Pushing from an
   old clone would bring the old history back.

This changes commit hashes, breaks links to old commits, and drops signatures.
Old details inside files are changed only with -files. Forks, archives, other
people's clones and GitHub's cached commits can still show the old details.
Keep this folder private: it holds your old names, addresses and history.
`, settings, u.Login, address)
	rules := messageRules(u, r, address)
	for _, l := range r.Leaks {
		if l.Kind != "ticket" {
			affected[l.Repo] = true
		}
	}
	if utc || files {
		for _, st := range r.RepoStats {
			if st.Mine > 0 {
				affected[st.Name] = true
			}
		}
	}
	for _, st := range r.RepoStats {
		if st.Fork {
			delete(affected, st.Name) // rewriting a fork cuts it off from upstream
		}
	}
	traces := ""
	for _, t := range append(sortedKeys(exposedSet(r)), r.OldLogins...) {
		traces += t + "\n"
	}
	extra := ""
	if rules != "" {
		extra += ` --replace-message "$kit/messages.txt"`
	}
	if files && rules != "" {
		extra += ` --replace-text "$kit/messages.txt"`
	}
	if utc {
		extra += ` --commit-callback '
commit.author_date = commit.author_date.split()[0] + b" +0000"
commit.committer_date = commit.committer_date.split()[0] + b" +0000"'`
	}
	script := fmt.Sprintf(rewrite, u.Login, strings.Join(sortedKeys(affected), " "), extra)
	for _, f := range []struct {
		name, body string
		mode       os.FileMode
	}{
		{"mailmap.txt", mm.String(), 0o600},
		{"messages.txt", rules, 0o600},
		{"traces.txt", traces, 0o600},
		{"pre-commit", fmt.Sprintf(hook, address), 0o755},
		{"rewrite.sh", script, 0o755},
		{"STEPS.txt", steps, 0o644},
	} {
		if err := os.WriteFile(filepath.Join(dir, f.name), []byte(f.body), f.mode); err != nil {
			return err
		}
	}
	return nil
}
