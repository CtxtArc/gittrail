// gittrail shows what a GitHub user's public Git history reveals about them,
// and helps them clean it up.
//
//	gittrail diagnostic   report what your history reveals
//	gittrail anonymize    rewrite it under one identity
//	gittrail find-sensitive   look for your own words in commits and files
//	gittrail demo         report on a fictional developer, offline
//
// Give it any GitHub username, no sign-in needed. Without one it uses the account
// signed in through gh or GITHUB_TOKEN, or the one set in owner.go. Looking inside
// files with diagnostic -deep always needs a sign-in.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	safeEmail = regexp.MustCompile(`^[A-Za-z0-9._+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	apiBase   = "https://api.github.com"
	client    = &http.Client{Timeout: 30 * time.Second}
	validUser = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
)

type User struct {
	ID       int64    `json:"id"`
	Declared []string `json:"-"` // other names and emails you say are yours
	Public   string   `json:"-"` // address the user chose to show
	Login    string   `json:"login"`
	Name     string   `json:"name"`
	Email    string   `json:"email"`
}

type Repo struct {
	Name     string `json:"name"`
	CloneURL string `json:"clone_url"`
	Fork     bool   `json:"fork"`
}

// ownerID is the account this copy belongs to. It is set in owner.go, if present.
var ownerID int64

// token comes from GITHUB_TOKEN, or from the gh command if it is signed in.
var token = sync.OnceValue(func() string {
	if t := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); t != "" {
		return t
	}
	out, err := exec.Command("gh", "auth", "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
})

func getJSON(path string, out any) error {
	req, err := http.NewRequest("GET", apiBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gittrail")
	if t := token(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(resp.Body).Decode(out)
	case http.StatusNotFound:
		return errors.New("not found on GitHub")
	case http.StatusForbidden, http.StatusTooManyRequests:
		return errors.New("GitHub refused the request, probably rate limiting: set GITHUB_TOKEN to raise the limit")
	}
	return fmt.Errorf("GitHub API returned %s", resp.Status)
}

func listRepos(login string) ([]Repo, error) {
	var all []Repo
	for page := 1; ; page++ {
		var batch []Repo
		if err := getJSON(fmt.Sprintf("/users/%s/repos?type=owner&per_page=100&page=%d", login, page), &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			return all, nil
		}
	}
}

const logFormat = "--format=%H%x1f%an%x1f%ae%x1f%aI%x1f%cn%x1f%ce%x1f%cI%x1f%B"

func readCommits(repo Repo, dir string) ([]Commit, error) {
	out, err := exec.Command("git", "--git-dir", dir, "log", "--all", "-z", logFormat).Output()
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for _, line := range strings.Split(string(out), "\x00") {
		p := strings.SplitN(line, "\x1f", 8)
		if len(p) != 8 {
			continue
		}
		at, err1 := time.Parse(time.RFC3339, p[3])
		ct, err2 := time.Parse(time.RFC3339, p[6])
		if err1 != nil || err2 != nil {
			continue
		}
		commits = append(commits, Commit{Repo: repo.Name, SHA: p[0], Fork: repo.Fork, Message: p[7],
			Author: Sig{p[1], p[2], at}, Committer: Sig{p[4], p[5], ct}})
	}
	return commits, nil
}

// collect clones the repos in parallel, without file contents, and reads their logs.
func collect(repos []Repo, workers int) (commits []Commit, scanned int, err error) {
	tmp, err := os.MkdirTemp("", "gittrail-")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(tmp)

	jobs := make(chan int)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < max(1, workers); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				dir := filepath.Join(tmp, fmt.Sprintf("%d.git", i))
				cmd := exec.Command("git", "clone", "--quiet", "--bare", "--filter=blob:none", "--", repos[i].CloneURL, dir)
				cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
				cloneErr := cmd.Run()
				var found []Commit
				if cloneErr == nil {
					found, cloneErr = readCommits(repos[i], dir)
				}
				os.RemoveAll(dir)

				mu.Lock()
				if cloneErr != nil {
					fmt.Fprintf(os.Stderr, "  %s: %s (%v)\n", repos[i].Name, yellow("skipped"), cloneErr)
				} else {
					fmt.Printf("  %s: %s\n", repos[i].Name, dim(fmt.Sprintf("%d commits", len(found))))
					commits = append(commits, found...)
					scanned++
				}
				mu.Unlock()
			}
		}()
	}
	for i := range repos {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return commits, scanned, nil
}

var errSignIn = errors.New("run `gh auth login` or set GITHUB_TOKEN")

// account returns the given user, or else the owner of this copy, or else the
// signed-in user, with their public repos.
func account(login string) (User, []Repo, error) {
	var user User
	if login != "" {
		if !validUser.MatchString(login) {
			return user, nil, fmt.Errorf("%q is not a GitHub username", login)
		}
		if err := getJSON("/users/"+login, &user); err != nil {
			return user, nil, fmt.Errorf("could not read account %s: %w", login, err)
		}
		repos, err := listRepos(user.Login)
		return user, repos, err
	}

	path := "/user"
	if ownerID != 0 {
		path = fmt.Sprintf("/user/%d", ownerID)
	} else if token() == "" {
		return user, nil, fmt.Errorf("give a username, or sign in to use your own account: %w", errSignIn)
	}
	if err := getJSON(path, &user); err != nil {
		return user, nil, fmt.Errorf("could not read your account: %w", err)
	}
	repos, err := listRepos(user.Login)
	return user, repos, err
}

// scan clones and analyses the public repos of the account.
func scan(login, email, also string, workers int) (User, []Repo, *Report, error) {
	user, repos, err := account(login)
	if err != nil {
		return user, nil, nil, err
	}
	user.Public = email
	for _, v := range strings.Split(also, ",") {
		if v = strings.TrimSpace(v); v != "" {
			user.Declared = append(user.Declared, v)
		}
	}
	fmt.Printf("%s Scanning %d public repos of %s\n", cyan("[*]"), len(repos), boldCyan(user.Login))
	commits, scanned, err := collect(repos, workers)
	if err != nil {
		return user, nil, nil, err
	}
	return user, repos, analyse(user, commits, scanned), nil
}

// parseList accepts options before, between or after the other arguments.
func parseList(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest, args = append(rest, fs.Arg(0)), fs.Args()[1:]
	}
}

// parseArgs accepts an optional username, with options before or after it.

func parseArgs(fs *flag.FlagSet, args []string) (string, error) {
	names, err := parseList(fs, args)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", nil
	}
	if len(names) > 1 {
		return "", fmt.Errorf("usage: gittrail %s [options] [username]", fs.Name())
	}
	return names[0], nil
}

func checkEmail(e string) error {
	if e != "" && !safeEmail.MatchString(e) {
		return errors.New("-email is not a valid address")
	}
	return nil
}

func writeReport(r *Report, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := page.Execute(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println("\n" + boldCyan("=== What a stranger could learn ==="))
	for _, n := range r.Findings {
		fmt.Println("  "+cyan("-"), n)
	}
	if len(r.Fixes) > 0 {
		fmt.Println("\n" + boldCyan("=== What to fix ==="))
	}
	for _, f := range r.Fixes {
		fmt.Printf("  [%s] %s\n", level(f.Level), f.Problem)
		if len(f.Where) > 0 {
			fmt.Println("      commits:", dim(strings.Join(f.Where, ", ")))
		}
		if len(f.Files) > 0 {
			fmt.Println("      files:  ", dim(strings.Join(f.Files, ", ")))
		}
		fmt.Println("      "+green("->"), f.How)
	}
	for _, c := range r.Changes {
		fmt.Println("  "+cyan("*"), c)
	}
	fmt.Println("\n"+cyan("[*]"), "Report:", boldCyan(path))
	return nil
}

func diagnostic(args []string) error {
	fs := flag.NewFlagSet("diagnostic", flag.ContinueOnError)
	output := fs.String("o", "gittrail-report.html", "report file")
	jsonOut := fs.String("json", "", "also save the report as JSON, for -compare later")
	deep := fs.Bool("deep", false, "also look inside files, now and in the past (needs a sign-in)")
	compare := fs.String("compare", "", "earlier JSON report to compare with")
	email := fs.String("email", "", "address you are happy to show, not flagged as exposed")
	also := fs.String("also", "", "other names or emails of yours, separated by commas")
	workers := fs.Int("j", 8, "repos to clone at once")
	login, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := checkEmail(*email); err != nil {
		return err
	}
	if *deep && token() == "" {
		return fmt.Errorf("-deep needs a sign-in: %w", errSignIn)
	}
	var old *Report
	if *compare != "" {
		if old, err = loadReport(*compare); err != nil {
			return err
		}
	}
	user, repos, report, err := scan(login, *email, *also, *workers)
	if err != nil {
		return err
	}
	var files map[string][]string
	if *deep {
		fmt.Println(cyan("[*]"), "Looking inside files")
		files = scanFiles(repos, traceTerms(report), *workers)
	}
	// This computer's own settings say nothing about somebody else's account.
	var gitEmail, localUser string
	if login == "" || user.ID == ownerID {
		out, _ := exec.Command("git", "config", "--global", "user.email").Output()
		gitEmail, localUser = strings.TrimSpace(string(out)), os.Getenv("USER")
	}
	report.Fixes = buildFixes(user, report, files, gitEmail, localUser)
	if old != nil {
		if !strings.EqualFold(old.Login, report.Login) {
			return fmt.Errorf("%s is a report about %s", *compare, old.Login)
		}
		report.Changes = compareReports(old, report)
	}
	if *jsonOut != "" {
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*jsonOut, b, 0o600); err != nil {
			return err
		}
	}
	return writeReport(report, *output)
}

func runKit(dir string, args ...string) error {
	cmd := exec.Command("sh", append([]string{filepath.Join(dir, "rewrite.sh")}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func anonymize(args []string) error {
	fs := flag.NewFlagSet("anonymize", flag.ContinueOnError)
	email := fs.String("email", "", "address to put on every commit (default: GitHub noreply)")
	utc := fs.Bool("utc", false, "also move commit times to UTC, hiding your timezone")
	files := fs.Bool("files", false, "also replace old names and emails inside text files, in all history")
	push := fs.Bool("push", false, "force-push an earlier rewrite, asking for each repo")
	dir := fs.String("dir", "gittrail-fix", "folder for the rewritten repos and backups")
	also := fs.String("also", "", "other names or emails of yours, separated by commas")
	workers := fs.Int("j", 8, "repos to clone at once")
	login, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if err := checkEmail(*email); err != nil {
		return err
	}
	_, statErr := os.Stat(filepath.Join(*dir, "rewrite.sh"))
	if *push {
		if statErr != nil {
			return fmt.Errorf("nothing to push in %s: run anonymize without -push first", *dir)
		}
		return runKit(*dir, "--push")
	}
	if statErr == nil {
		return fmt.Errorf("%s already holds a rewrite: push it with -push, or move the folder away", *dir)
	}
	if exec.Command("git", "filter-repo", "--version").Run() != nil {
		return errors.New("git-filter-repo is missing: install it first")
	}
	user, _, report, err := scan(login, *email, *also, *workers)
	if err != nil {
		return err
	}
	if err := writeFixKit(*dir, user, report, *utc, *files); err != nil {
		return err
	}
	fmt.Println()
	if err := runKit(*dir); err != nil {
		return fmt.Errorf("rewrite stopped, nothing was pushed: %w", err)
	}
	fmt.Printf(cyan("[*]")+" Read %s, then push with: gittrail anonymize -push -dir %s\n", filepath.Join(*dir, "STEPS.txt"), *dir)
	return nil
}

func demo(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	output := fs.String("o", "gittrail-demo.html", "report file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	user, commits, repos := demoData()
	report := analyse(user, commits, repos)
	report.Fixes = buildFixes(user, report, nil, "", "")
	report.Demo = true
	return writeReport(report, *output)
}

func run(args []string) error {
	commands := map[string]func([]string) error{"diagnostic": diagnostic, "anonymize": anonymize, "demo": demo, "find-sensitive": findSensitive}
	if len(args) > 0 && commands[args[0]] != nil {
		return commands[args[0]](args[1:])
	}
	return errors.New(`choose a command:
  gittrail diagnostic [username]
                        report what the history reveals, -deep to search files too
  gittrail anonymize    rewrite it under one identity, locally first
  gittrail find-sensitive "word" -words list.txt
                        look for your own words in commits and files
  gittrail demo         report on a fictional developer, offline
Add -h after a command to see its options.`)
}

func main() {
	if color {
		banner()
	}
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, red("gittrail:"), err)
		os.Exit(1)
	}
}
