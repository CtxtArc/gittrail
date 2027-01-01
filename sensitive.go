package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Hit is one place a word was found.
type Hit struct {
	Repo, Path, SHA, Short, Date string
	Line                         int
}

// WordResult lists every place one word or sentence was found.
type WordResult struct {
	Word                                 string
	Files, Messages, Signatures, History []Hit
}

func (w *WordResult) Total() int {
	return len(w.Files) + len(w.Messages) + len(w.Signatures) + len(w.History)
}

// loadWords reads one word or sentence per line. Blank lines and # comments are skipped.
func loadWords(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var words []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if w := strings.TrimSpace(sc.Text()); w != "" && !strings.HasPrefix(w, "#") {
			words = append(words, w)
		}
	}
	return words, sc.Err()
}

func short(sha string) string { return sha[:min(7, len(sha))] }

// searchRepo looks for one word in a bare clone: files, commit messages,
// author and committer signatures, history.
func searchRepo(name, dir, word string) (files, messages, signatures, history []Hit) {
	git := func(args ...string) string {
		out, _ := exec.Command("git", append([]string{"--git-dir", dir, "-c", "core.quotePath=false"}, args...)...).Output()
		return string(out)
	}
	for _, line := range strings.Split(git("grep", "-I", "-i", "-n", "-z", "-F", "-e", word, "HEAD"), "\n") {
		p := strings.SplitN(line, "\x00", 3) // HEAD:path, line number, text
		if len(p) == 3 {
			n, _ := strconv.Atoi(p[1])
			files = append(files, Hit{Repo: name, Path: strings.TrimPrefix(p[0], "HEAD:"), Line: n})
		}
	}
	// Compiled files often hold home folder paths. They have no line numbers.
	text := map[string]bool{}
	for _, h := range files {
		text[h.Path] = true
	}
	for _, p := range strings.Split(git("grep", "-a", "-i", "-l", "-z", "-F", "-e", word, "HEAD"), "\x00") {
		if p = strings.TrimPrefix(p, "HEAD:"); p != "" && !text[p] {
			files = append(files, Hit{Repo: name, Path: p})
		}
	}
	for _, line := range strings.Split(git("log", "--all", "-i", "-F", "--grep="+word, "--format=%H%x1f%as"), "\n") {
		if sha, date, ok := strings.Cut(line, "\x1f"); ok {
			messages = append(messages, Hit{Repo: name, SHA: sha, Short: short(sha), Date: date})
		}
	}
	for _, line := range strings.Split(git("log", "--all", "--format=%H%x1f%as%x1f%an <%ae>%x1f%cn <%ce>"), "\n") {
		p := strings.SplitN(line, "\x1f", 3)
		if len(p) == 3 && strings.Contains(strings.ToLower(p[2]), strings.ToLower(word)) {
			signatures = append(signatures, Hit{Repo: name, SHA: p[0], Short: short(p[0]), Date: p[1]})
		}
	}
	log := git("log", "--all", "-a", "-i", "-G"+regexp.QuoteMeta(word), "--name-only", "--format=%x00%H%x1f%as")
	for _, entry := range strings.Split(log, "\x00") {
		lines := strings.Split(strings.TrimSpace(entry), "\n")
		sha, date, ok := strings.Cut(lines[0], "\x1f")
		if !ok {
			continue
		}
		for _, path := range lines[1:] {
			if path != "" {
				history = append(history, Hit{Repo: name, Path: path, SHA: sha, Short: short(sha), Date: date})
			}
		}
	}
	return files, messages, signatures, history
}

func searchWords(repos []Repo, words []string, workers int) []*WordResult {
	results := make([]*WordResult, len(words))
	for i, w := range words {
		results[i] = &WordResult{Word: w}
	}
	var mu sync.Mutex
	eachClone(repos, workers, func(repo Repo, dir string) {
		for _, r := range results {
			f, m, s, h := searchRepo(repo.Name, dir, r.Word)
			mu.Lock()
			r.Files, r.Messages = append(r.Files, f...), append(r.Messages, m...)
			r.Signatures, r.History = append(r.Signatures, s...), append(r.History, h...)
			mu.Unlock()
		}
	})
	for _, r := range results {
		for _, hits := range [][]Hit{r.Files, r.Messages, r.Signatures, r.History} {
			sort.SliceStable(hits, func(i, j int) bool { return hits[i].Repo < hits[j].Repo })
		}
	}
	return results
}

func repoCounts(hits []Hit) string {
	n := map[string]int{}
	for _, h := range hits {
		n[h.Repo]++
	}
	var out []string
	for _, r := range sortedKeys(n) {
		out = append(out, fmt.Sprintf("%s (%d)", r, n[r]))
	}
	return strings.Join(out, ", ")
}

func findSensitive(args []string) error {
	fs := flag.NewFlagSet("find-sensitive", flag.ContinueOnError)
	list := fs.String("words", "", "file with one word or sentence per line, # for comments")
	login := fs.String("user", "", "GitHub username to search (default: your account)")
	output := fs.String("o", "gittrail-sensitive.html", "report file")
	workers := fs.Int("j", 8, "repos to clone at once")
	words, err := parseList(fs, args)
	if err != nil {
		return err
	}
	if *list != "" {
		more, err := loadWords(*list)
		if err != nil {
			return err
		}
		words = append(words, more...)
	}
	seen := map[string]bool{}
	unique := words[:0]
	for _, w := range words {
		if k := strings.ToLower(w); !seen[k] {
			seen[k] = true
			unique = append(unique, w)
		}
	}
	words = unique
	if len(words) == 0 {
		return errors.New(`nothing to look for: gittrail find-sensitive "a word" "a sentence" -words words.txt`)
	}
	user, repos, err := account(*login)
	if err != nil {
		return err
	}
	fmt.Printf("%s Looking for %d words or sentences in the public repos of %s\n\n", cyan("[*]"), len(words), boldCyan(user.Login))
	results := searchWords(repos, words, *workers)
	for _, r := range results {
		if r.Total() == 0 {
			fmt.Printf("  [%s]    %s\n", green("ok"), r.Word)
			continue
		}
		fmt.Printf("  [%s] %s\n", red("FOUND"), r.Word)
		last := ""
		for _, h := range r.Files {
			if p := h.Repo + "/" + h.Path; p != last {
				if h.Line == 0 {
					fmt.Printf("      file:     %s (binary, delete it from history)\n", p)
				} else {
					fmt.Printf("      file:     %s:%d\n", p, h.Line)
				}
				last = p
			}
		}
		if len(r.Messages) > 0 {
			fmt.Println("      messages:", repoCounts(r.Messages))
		}
		if len(r.Signatures) > 0 {
			fmt.Println("      authors: ", repoCounts(r.Signatures))
		}
		if len(r.History) > 0 {
			fmt.Println("      history: ", repoCounts(r.History))
		}
	}
	f, err := os.Create(*output)
	if err != nil {
		return err
	}
	if err := sensitivePage.Execute(f, map[string]any{"Login": user.Login, "Results": results}); err != nil {
		f.Close()
		return err
	}
	fmt.Println("\n"+cyan("[*]"), "Report:", boldCyan(*output), "(keep it private, it lists the words you searched for)")
	return f.Close()
}

var sensitivePage = template.Must(template.New("sensitive").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Sensitive words in {{.Login}}'s repos</title>
<style>
body{font:16px/1.55 system-ui,sans-serif;max-width:900px;margin:40px auto;padding:0 20px;color:#1b2530;background:#fff}
section{border-top:1px solid #d9dfe5;padding:8px 0;overflow-wrap:anywhere}h2{margin:8px 0;font-size:20px}
.found{color:#a8321d}.ok{color:#2b6b3f}summary{cursor:pointer}ul{margin:6px 0;padding-left:22px;font-size:14px}code{background:#eef2f5;padding:2px 5px}
</style></head><body>
<h1>Sensitive words in {{.Login}}'s repos</h1>
<p>Keep this page private: it lists the words you searched for.</p>
{{$login := .Login}}{{range .Results}}<section>
<h2 class="{{if .Total}}found{{else}}ok{{end}}">{{.Word}}</h2>
{{if not .Total}}<p>Not found.</p>{{end}}
{{if .Files}}<details open><summary>In files now: {{len .Files}} lines</summary><ul>
{{range .Files}}<li><a href="https://github.com/{{$login}}/{{.Repo}}/blob/HEAD/{{.Path}}{{if .Line}}#L{{.Line}}{{end}}">{{.Repo}}/{{.Path}}{{if .Line}}:{{.Line}}{{else}} (binary){{end}}</a></li>{{end}}</ul></details>{{end}}
{{if .Messages}}<details><summary>In commit messages: {{len .Messages}}</summary><ul>
{{range .Messages}}<li>{{.Repo}} <a href="https://github.com/{{$login}}/{{.Repo}}/commit/{{.SHA}}"><code>{{.Short}}</code></a> {{.Date}}</li>{{end}}</ul></details>{{end}}
{{if .Signatures}}<details><summary>In author or committer names and emails: {{len .Signatures}} commits</summary><ul>
{{range .Signatures}}<li>{{.Repo}} <a href="https://github.com/{{$login}}/{{.Repo}}/commit/{{.SHA}}"><code>{{.Short}}</code></a> {{.Date}}</li>{{end}}</ul></details>{{end}}
{{if .History}}<details><summary>Added or removed in history: {{len .History}} changes</summary><ul>
{{range .History}}<li>{{.Repo}} <a href="https://github.com/{{$login}}/{{.Repo}}/commit/{{.SHA}}"><code>{{.Short}}</code></a> {{.Date}} {{.Path}}</li>{{end}}</ul></details>{{end}}
</section>{{end}}
</body></html>
`))
