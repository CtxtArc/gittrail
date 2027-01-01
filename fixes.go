package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Fix is one thing to clean up, with every place it appears.
type Fix struct {
	Level, Problem, How string
	Where, Files        []string
}

// traceTerms are the old usernames and addresses worth looking for inside files.
func traceTerms(r *Report) []string {
	return append(sortedKeys(exposedSet(r)), r.OldLogins...)
}

// eachClone makes a full bare clone of every repo that is not a fork, in
// parallel, and hands it to visit. The clones are deleted afterwards.
func eachClone(repos []Repo, workers int, visit func(repo Repo, dir string)) {
	tmp, err := os.MkdirTemp("", "gittrail-files-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "  "+yellow("files not checked:"), err)
		return
	}
	defer os.RemoveAll(tmp)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < max(1, workers); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				dir := filepath.Join(tmp, fmt.Sprintf("%d.git", i))
				cmd := exec.Command("git", "clone", "--quiet", "--bare", "--", repos[i].CloneURL, dir)
				cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
				if err := cmd.Run(); err != nil {
					fmt.Fprintf(os.Stderr, "  %s: %s (%v)\n", repos[i].Name, yellow("NOT CHECKED"), err)
					continue
				}
				visit(repos[i], dir)
				os.RemoveAll(dir)
			}
		}()
	}
	for i, repo := range repos {
		if !repo.Fork {
			jobs <- i
		}
	}
	close(jobs)
	wg.Wait()
}

// scanFiles looks for the terms inside the files of each repo, now and in the past.
func scanFiles(repos []Repo, terms []string, workers int) map[string][]string {
	found := map[string][]string{}
	if len(terms) == 0 {
		return found
	}
	var mu sync.Mutex
	eachClone(repos, workers, func(repo Repo, dir string) {
		for _, term := range terms {
			var hits []string
			files, _, _, history := searchRepo(repo.Name, dir, term)
			for _, h := range files {
				p := h.Repo + "/" + h.Path
				if h.Line == 0 {
					p += " (binary: delete it from history, anonymize can't edit it)"
				}
				if len(hits) == 0 || hits[len(hits)-1] != p {
					hits = append(hits, p)
				}
			}
			if len(hits) == 0 && len(history) > 0 {
				hits = append(hits, repo.Name+" (older versions or other branches)")
			}
			mu.Lock()
			found[term] = append(found[term], hits...)
			mu.Unlock()
		}
	})
	for _, hits := range found {
		sort.Strings(hits)
	}
	return found
}

// buildFixes turns the report into a to-do list, most serious first.
// gitEmail is the address this computer puts on new commits, and localUser its
// account name, if known.
func buildFixes(u User, r *Report, files map[string][]string, gitEmail, localUser string) []Fix {
	var fixes []Fix
	where := func(match func(*Identity) bool) []string {
		perRepo := map[string]int{}
		for _, id := range r.Identities {
			if match(id) {
				for repo, use := range id.repoSet {
					perRepo[repo] += use.Commits
				}
			}
		}
		names := sortedKeys(perRepo)
		sort.SliceStable(names, func(i, j int) bool { return perRepo[names[i]] > perRepo[names[j]] })
		for i, n := range names {
			names[i] = fmt.Sprintf("%s (%d)", n, perRepo[n])
		}
		return names
	}
	rewrite := "Rewrite it with: gittrail anonymize -files"
	if u.Public != "" {
		rewrite += " -email " + u.Public
	}

	if realEmail(gitEmail) && !strings.EqualFold(gitEmail, u.Public) {
		fixes = append(fixes, Fix{Level: "high", Problem: "This computer still signs new commits with " + gitEmail,
			How: "Do this first, or the leak continues: git config --global user.email <the address you want>"})
	}
	for _, old := range r.OldLogins {
		if strings.EqualFold(localUser, old) {
			fixes = append(fixes, Fix{Level: "medium", Problem: "Your account on this computer is still called " + old,
				How: "Generated files such as compile_commands.json contain /home/" + old + ". Add them to .gitignore, or the name comes back."})
		}
	}
	for _, e := range sortedKeys(exposedSet(r)) {
		fixes = append(fixes, Fix{Level: "high", Problem: "Remove the email " + e, How: rewrite, Files: files[e],
			Where: where(func(id *Identity) bool { return id.Email == e })})
	}
	for _, old := range r.OldLogins {
		fixes = append(fixes, Fix{Level: "high", Problem: "Remove the old username " + old, How: rewrite, Files: files[old],
			Where: where(func(id *Identity) bool {
				m := ghNoreply.FindStringSubmatch(id.Email)
				return strings.EqualFold(id.Name, old) || (m != nil && strings.EqualFold(m[2], old))
			})})
	}
	if w := where(func(id *Identity) bool {
		return id.Status == "machine name" || (strings.Contains(id.Name, "@") && emailStatus(id.Name) == "machine name")
	}); len(w) > 0 {
		fixes = append(fixes, Fix{Level: "medium", Problem: "Remove the computer name from your signature", Where: w,
			How: `Set a plain name: git config --global user.name "` + u.Login + `". ` + rewrite})
	}
	for _, l := range r.Leaks {
		if l.Kind != "ticket" {
			fixes = append(fixes, Fix{Level: "medium", Problem: "Commit messages show a private " + l.Kind + ": " + l.Value,
				Where: []string{fmt.Sprintf("%s (%d)", l.Repo, l.Commits)}, How: rewrite})
		}
	}
	if r.Others > 0 {
		fixes = append(fixes, Fix{Level: "check", Problem: fmt.Sprintf("Commits by people I don't recognise: %d", r.Others),
			How: `See "other" under All contributors. If a name is yours, run again with -also "name".`})
	}
	if r.Mine > 0 {
		fixes = append(fixes, Fix{Level: "optional", Problem: "Commit times show your timezone and routine",
			How: "Add -utc to anonymize to hide the timezone. The hours themselves stay visible."})
	}
	return fixes
}
