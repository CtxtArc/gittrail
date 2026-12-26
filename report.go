package main

import (
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"
)

const githubBot = "noreply@github.com" // committer on web edits and merges

type Sig struct {
	Name, Email string
	When        time.Time
}

type Commit struct {
	Repo, SHA         string
	Fork              bool
	Message           string
	Author, Committer Sig
}

// RepoUse is one repo an identity committed to.
type RepoUse struct {
	Name, First, Last string
	Commits           int
	Log               []CommitRef
}

// CommitRef points to one commit, for the lists in the report.
type CommitRef struct{ SHA, Short, Date string }

type Identity struct {
	Name, Email, First, Last string
	Exposed                  bool
	IsTarget, IsBot          bool
	Status, Why              string
	Commits, Repos           int
	RepoList                 []*RepoUse
	repoSet                  map[string]*RepoUse
}

type Cell struct {
	Title string
	Style template.CSS
}

type Row struct {
	Label string
	Cells []Cell
}

type Month struct{ Month, Offsets string }

type RepoStat struct {
	Name                      string
	Fork                      bool
	Total, Mine, Bots, Others int
}

type Report struct {
	Login                      string
	Demo                       bool
	Total, Mine, Others, Repos int
	Bots                       int
	OldLogins                  []string
	Leaks                      []*Leak
	RepoStats                  []*RepoStat
	Changes                    []string
	Fixes                      []Fix
	Findings                   []string
	Identities                 []*Identity
	Contributors               []*Identity
	Hours                      []int
	Heat                       []Row
	Months                     []Month
}

func isNoreply(email string) bool {
	return email == githubBot || strings.HasSuffix(email, "@users.noreply.github.com")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortIdentities(list []*Identity) {
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Commits != b.Commits {
			return a.Commits > b.Commits
		}
		return a.Name+a.Email < b.Name+b.Email
	})
}

// analyse builds the report including all contributors across the scanned repos.
func analyse(u User, commits []Commit, repos int) *Report {
	r := &Report{Login: u.Login, Repos: repos}
	links := linkIdentities(u, commits)
	r.OldLogins = oldLogins(u, links)
	isMe := func(s Sig) bool { return links[sigKey(s)] != "" }
	leaks := map[string]*Leak{}
	stats := map[string]*RepoStat{}
	var times []time.Time
	// Originals first, so commits repeated in a fork count for the original.
	sort.SliceStable(commits, func(i, j int) bool {
		if commits[i].Fork != commits[j].Fork {
			return !commits[i].Fork
		}
		return commits[i].Repo < commits[j].Repo
	})
	targetIDs := map[string]*Identity{}
	allIDs := map[string]*Identity{}
	seen := map[string]bool{}
	heat := [7][24]int{}
	byHour := [24]int{}
	months := map[string]map[string]int{}

	record := func(pool map[string]*Identity, s Sig, repo, sha string, first, isTarget bool) {
		email := strings.ToLower(s.Email)
		key := s.Name + "\x00" + email
		id := pool[key]
		if id == nil {
			id = &Identity{
				Name:     s.Name,
				Email:    email,
				Status:   emailStatus(email),
				IsTarget: isTarget,
				IsBot:    isBot(s),
				Why:      links[key],
				repoSet:  map[string]*RepoUse{},
			}
			if isTarget && u.Public != "" && strings.EqualFold(email, u.Public) {
				id.Status = "public by choice"
			}
			id.Exposed = id.Status == "exposed"
			pool[key] = id
		}
		day := s.When.Format("2006-01-02")
		use := id.repoSet[repo]
		if use == nil {
			use = &RepoUse{Name: repo, First: day, Last: day}
			id.repoSet[repo] = use
		}
		use.Commits++
		use.Log = append(use.Log, CommitRef{sha, sha[:min(7, len(sha))], s.When.Format("2006-01-02 15:04 -07:00")})
		use.First, use.Last = min(use.First, day), max(use.Last, day)
		if !first {
			return
		}
		id.Commits++
		if id.First == "" || day < id.First {
			id.First = day
		}
		if day > id.Last {
			id.Last = day
		}
	}

	for _, c := range commits {
		first := !seen[c.SHA] // forks repeat the same commits
		seen[c.SHA] = true
		mine := isMe(c.Author)

		st := stats[c.Repo]
		if st == nil {
			st = &RepoStat{Name: c.Repo, Fork: c.Fork}
			stats[c.Repo] = st
		}
		st.Total++
		switch {
		case mine:
			st.Mine++
		case isBot(c.Author):
			st.Bots++
		default:
			st.Others++
		}

		if mine || !c.Fork { // upstream authors of a fork are only counted
			record(allIDs, c.Author, c.Repo, c.SHA, first, mine)
		}
		if mine {
			record(targetIDs, c.Author, c.Repo, c.SHA, first, true)
		}

		sameSig := c.Committer.Name == c.Author.Name && strings.EqualFold(c.Committer.Email, c.Author.Email)
		committerMine := isMe(c.Committer)
		if !sameSig && !strings.EqualFold(c.Committer.Email, githubBot) {
			if committerMine || !c.Fork {
				record(allIDs, c.Committer, c.Repo, c.SHA, first, committerMine)
			}
			if committerMine {
				record(targetIDs, c.Committer, c.Repo, c.SHA, first, true)
			}
		}

		if !first {
			continue
		}
		r.Total++
		if !mine {
			if isBot(c.Author) {
				r.Bots++
			} else {
				r.Others++
			}
			continue // times and messages are read for the scanned user only
		}
		r.Mine++
		times = append(times, c.Author.When)
		addLeaks(leaks, c.Repo, c.Message)

		when := c.Author.When
		heat[(int(when.Weekday())+6)%7][when.Hour()]++
		byHour[when.Hour()]++
		offset := "UTC" + when.Format("-07:00")
		m := when.Format("2006-01")
		if months[m] == nil {
			months[m] = map[string]int{}
		}
		months[m][offset]++
	}

	for _, id := range targetIDs {
		id.Repos = len(id.repoSet)
		r.Identities = append(r.Identities, id)
	}
	sortIdentities(r.Identities)

	for _, id := range allIDs {
		id.Repos = len(id.repoSet)
		for _, name := range sortedKeys(id.repoSet) {
			use := id.repoSet[name]
			sort.SliceStable(use.Log, func(i, j int) bool { return use.Log[i].Date > use.Log[j].Date })
			id.RepoList = append(id.RepoList, use)
		}
		sort.SliceStable(id.RepoList, func(i, j int) bool { return id.RepoList[i].Commits > id.RepoList[j].Commits })
		r.Contributors = append(r.Contributors, id)
	}
	sortIdentities(r.Contributors)

	peak := 1
	for _, day := range heat {
		for _, n := range day {
			peak = max(peak, n)
		}
	}
	for h := 0; h < 24; h++ {
		r.Hours = append(r.Hours, h)
	}
	for d, label := range []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"} {
		row := Row{Label: label}
		for h, n := range heat[d] {
			alpha := 0.06
			if n > 0 {
				alpha = 0.2 + 0.8*float64(n)/float64(peak)
			}
			row.Cells = append(row.Cells, Cell{fmt.Sprintf("%s %02d:00, %d commits", label, h, n),
				template.CSS(fmt.Sprintf("background:rgba(29,99,168,%.2f)", alpha))})
		}
		r.Heat = append(r.Heat, row)
	}
	for _, m := range sortedKeys(months) {
		var parts []string
		for _, o := range sortedKeys(months[m]) {
			parts = append(parts, fmt.Sprintf("%s (%d)", o, months[m][o]))
		}
		r.Months = append(r.Months, Month{m, strings.Join(parts, ", ")})
	}
	for _, k := range sortedKeys(leaks) {
		r.Leaks = append(r.Leaks, leaks[k])
	}
	for _, k := range sortedKeys(stats) {
		r.RepoStats = append(r.RepoStats, stats[k])
	}
	r.Findings = findings(r, times, byHour)
	return r
}

func findings(r *Report, times []time.Time, byHour [24]int) []string {
	var out []string
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }
	names, machines := map[string]bool{}, map[string]bool{}
	for _, id := range r.Identities {
		names[id.Name] = true
		for _, v := range []string{id.Name, id.Email} {
			if _, host, ok := strings.Cut(v, "@"); ok && emailStatus(v) == "machine name" {
				machines[strings.ToLower(host)] = true
			}
		}
	}
	if len(r.OldLogins) > 0 {
		add("Old usernames proven by the permanent account ID (%d): %s", len(r.OldLogins), strings.Join(r.OldLogins, ", "))
	}
	if emails := sortedKeys(exposedSet(r)); len(emails) > 0 {
		add("Real email addresses exposed (%d): %s", len(emails), strings.Join(emails, ", "))
	}
	if len(names) > 1 {
		add("Names tied to this account (%d): %s", len(names), strings.Join(sortedKeys(names), ", "))
	}
	if len(machines) > 0 {
		add("Computer names leaked: %s", strings.Join(sortedKeys(machines), ", "))
	}
	if len(r.Leaks) > 0 {
		add("Commit messages contain %d private-looking details, listed in the report.", len(r.Leaks))
	}
	if z := zoneFinding(times); z != "" {
		add("%s", z)
	}
	if r.Mine >= 20 {
		best, start := -1, 0
		for h := 0; h < 24; h++ {
			sum := 0
			for i := 0; i < 7; i++ {
				sum += byHour[(h+i)%24]
			}
			if best < 0 || sum < best {
				best, start = sum, h
			}
		}
		add("The quietest 7 hours are %02d:00-%02d:00 local time, a plausible guess at sleep.", start, (start+7)%24)
	}
	out = append(out, routineFindings(times)...)
	if r.Others > 0 {
		add("Commits by unmatched people: %d. Any that are yours can be added with -also \"old name\".", r.Others)
	}
	if len(out) == 0 {
		add("Nothing notable found.")
	}
	return out
}

// demoData invents a developer whose history leaks a job, a trip and a routine.
func demoData() (User, []Commit, int) {
	u := User{ID: 1001, Login: "pixel-heron", Name: "Robin Example"}
	home := time.FixedZone("", 3600)
	trip := time.FixedZone("", 9*3600)
	personal, work := "robin@personal.example", "r.example@employer.example"
	var commits []Commit
	add := func(repo, name, email string, t time.Time) {
		s := Sig{name, email, t}
		commits = append(commits, Commit{Repo: repo, SHA: fmt.Sprintf("demo%04d", len(commits)), Author: s, Committer: s})
	}
	add("old-site", "sleepy-otter", "1001+sleepy-otter@users.noreply.github.com", time.Date(2024, 11, 3, 21, 0, 0, 0, home))
	start := time.Date(2025, 1, 6, 0, 0, 0, 0, home)
	for d := 0; d < 84; d++ {
		day := start.AddDate(0, 0, d)
		zone := home
		if d >= 42 && d < 56 { // two weeks away
			zone = trip
		}
		at := func(h, m int) time.Time {
			return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, zone)
		}
		if d%3 != 2 {
			add("synth-toy", "pixel-heron", personal, at(20+d%4, d*7%60))
		}
		if d%5 == 0 {
			add("synth-toy", "pixel-heron", personal, at(d%2, 40))
		}
		if wd := day.Weekday(); zone == home && wd >= time.Monday && wd <= time.Friday && d%4 == 1 {
			add("dotfiles", "Robin Example", work, at(9+d%8, 15)) // forgot to switch identity
		}
		if d%14 == 6 {
			add("synth-toy", "Someone Else", "other@contributor.example", at(15, 0))
		}
	}
	commits[0].Message = "deploy from /home/robin to http://nas.local"
	return u, commits, 3
}

var page = template.Must(template.New("report").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Git trail of {{.Login}}</title>
<style>
body{font:16px/1.55 system-ui,sans-serif;max-width:900px;margin:40px auto;padding:0 20px;color:#1b2530;background:#fff}
.scroll{overflow-x:auto}table{border-collapse:collapse;width:100%}
.list td,.list th{text-align:left;padding:7px 10px;border-bottom:1px solid #d9dfe5}
.heat{table-layout:fixed;min-width:620px;font-size:12px}.heat td{height:22px;border:2px solid #fff}
b{color:#a8321d}code{background:#eef2f5;padding:2px 5px}.demo{background:#fff3cd;padding:10px 14px}
summary{cursor:pointer}details ul{margin:6px 0;padding-left:18px;font-size:14px}.list td{vertical-align:top}
.high{color:#a8321d;font-weight:600}.medium{color:#8a5a00;font-weight:600}
</style></head><body>
<h1>Git trail of {{.Login}}</h1>
{{if .Demo}}<p class="demo">Demo: this developer and all of this data are fictional.</p>{{end}}
<p>{{.Total}} unique commits across {{.Repos}} public repos ({{.Mine}} by {{.Login}}, {{.Bots}} by bots, {{.Others}} by other contributors).</p>
<h2>What a stranger could learn</h2><ul>{{range .Findings}}<li>{{.}}</li>{{end}}</ul>
{{if .Fixes}}<h2>What to fix</h2><div class="scroll"><table class="list">
<tr><th>Priority</th><th>Problem</th><th>Where (commits)</th><th>How</th></tr>
{{range .Fixes}}<tr><td class="{{.Level}}">{{.Level}}</td><td>{{.Problem}}</td><td>{{range .Where}}{{.}}<br>{{end}}{{if .Files}}<details><summary>Inside files: {{len .Files}}</summary><ul>{{range .Files}}<li>{{.}}</li>{{end}}</ul></details>{{end}}</td><td>{{.How}}</td></tr>
{{end}}</table></div>{{end}}
{{if .Changes}}<h2>Since the last report</h2><ul>{{range .Changes}}<li>{{.}}</li>{{end}}</ul>{{end}}
<h2>Matched identities ({{.Login}})</h2><div class="scroll"><table class="list">
<tr><th>Name</th><th>Email</th><th>Linked by</th><th>Status</th><th>Commits</th><th>Repos</th><th>Seen</th></tr>
{{range .Identities}}<tr><td>{{.Name}}</td><td>{{.Email}}</td><td>{{.Why}}</td><td>{{if .Exposed}}<b>exposed</b>{{else}}{{.Status}}{{end}}</td><td>{{.Commits}}</td><td>{{.Repos}}</td><td>{{.First}} to {{.Last}}</td></tr>
{{end}}</table></div>
<h2>All contributors</h2><p>Click a name for its repos, then a repo for its commits.</p><div class="scroll"><table class="list">
<tr><th>Name</th><th>Email</th><th>Role</th><th>Status</th><th>Commits</th><th>Repos</th><th>Seen</th></tr>
{{range .Contributors}}<tr><td><details><summary>{{.Name}}</summary><ul>{{range .RepoList}}<li><details><summary>{{.Name}}: {{.Commits}} commit{{if ne .Commits 1}}s{{end}}, {{.First}}{{if ne .First .Last}} to {{.Last}}{{end}}</summary>{{$repo := .Name}}<ul>{{range .Log}}<li><a href="https://github.com/{{$.Login}}/{{$repo}}/commit/{{.SHA}}"><code>{{.Short}}</code></a> {{.Date}}</li>{{end}}</ul></details></li>{{end}}</ul></details></td><td>{{.Email}}</td><td>{{if .IsTarget}}target{{else if .IsBot}}bot{{else}}other{{end}}</td><td>{{if .Exposed}}<b>exposed</b>{{else}}{{.Status}}{{end}}</td><td>{{.Commits}}</td><td>{{.Repos}}</td><td>{{.First}} to {{.Last}}</td></tr>
{{end}}</table></div>
{{if .Leaks}}<h2>Details in commit messages</h2><div class="scroll"><table class="list">
<tr><th>Kind</th><th>Found</th><th>Repo</th><th>Commits</th></tr>
{{range .Leaks}}<tr><td>{{.Kind}}</td><td>{{.Value}}</td><td>{{.Repo}}</td><td>{{.Commits}}</td></tr>
{{end}}</table></div>{{end}}
<h2>Repos</h2><div class="scroll"><table class="list">
<tr><th>Repo</th><th>Commits</th><th>{{.Login}}</th><th>Bots</th><th>Others</th></tr>
{{range .RepoStats}}<tr><td>{{.Name}}{{if .Fork}} (fork){{end}}</td><td>{{.Total}}</td><td>{{.Mine}}</td><td>{{.Bots}}</td><td>{{.Others}}</td></tr>
{{end}}</table></div>
<h2>Commit times (local)</h2><div class="scroll"><table class="heat">
<tr><th></th>{{range .Hours}}<th>{{.}}</th>{{end}}</tr>
{{range .Heat}}<tr><th>{{.Label}}</th>{{range .Cells}}<td title="{{.Title}}" style="{{.Style}}"></td>{{end}}</tr>
{{end}}</table></div>
<h2>UTC offsets by month</h2><div class="scroll"><table class="list">
{{range .Months}}<tr><td>{{.Month}}</td><td>{{.Offsets}}</td></tr>{{end}}</table></div>
<h2>Reducing the trail</h2><ul>
<li>In GitHub's email settings, keep your address private and block pushes that expose it.</li>
<li>Set <code>git config --global user.email</code> to your GitHub noreply address.</li>
<li>Commit with <code>TZ=UTC git commit</code> to hide your offset.</li>
<li><code>git filter-repo --mailmap</code> can rewrite old identities, but it changes commit hashes and cannot reach existing clones, forks or cached copies.</li>
</ul><p>Git names, emails and dates are self-declared, so treat these as clues rather than proof.</p>
</body></html>
`))
