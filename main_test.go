package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectAndReport(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	if out, err := exec.Command("git", "init", "-q", src).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	commit := func(name, email, date string) {
		cmd := exec.Command("git", "-C", src, "commit", "-q", "--allow-empty", "-m", "x")
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+email, "GIT_AUTHOR_DATE="+date,
			"GIT_COMMITTER_NAME="+name, "GIT_COMMITTER_EMAIL="+email, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	commit("alice", "alice@home.test", "2025-01-01T10:00:00+0100")
	commit("Alice & Co", "alice@work.test", "2025-02-01T10:00:00+0900")
	commit("bob", "bob@secret.test", "2025-02-02T10:00:00+0000")

	url := "file://" + src
	commits, n, err := collect([]Repo{{"a", url, false}, {"fork", url, true}, {"broken", url + "-missing", false}}, 3)
	if err != nil || n != 2 {
		t.Fatalf("scanned %d, err %v", n, err)
	}
	r := analyse(User{Login: "alice", Name: "Alice & Co"}, commits, n)
	if r.Mine != 2 || r.Others != 1 || len(r.Identities) != 2 || r.Identities[0].Repos != 2 {
		t.Fatalf("unexpected report: %+v", r)
	}
	var sb strings.Builder
	if err := page.Execute(&sb, r); err != nil {
		t.Fatal(err)
	}
	for _, id := range r.Contributors {
		for _, use := range id.RepoList {
			if len(use.Log) != use.Commits {
				t.Errorf("%s in %s: %d hashes for %d commits", id.Name, use.Name, len(use.Log), use.Commits)
			}
			for _, c := range use.Log {
				if len(c.SHA) != 40 || !strings.Contains(sb.String(), "https://github.com/alice/"+use.Name+"/commit/"+c.SHA) {
					t.Errorf("no link for %q", c.SHA)
				}
			}
		}
	}
	if !strings.Contains(sb.String(), "bob@secret.test") {
		t.Error("email is not shown in full")
	}
	if !strings.Contains(sb.String(), "UTC+09:00") && !strings.Contains(sb.String(), "UTC&#43;09:00") {
		t.Error("offset missing")
	}
	if strings.Contains(sb.String(), "ZgotmplZ") {
		t.Error("template rejected a value")
	}
}

func TestLinking(t *testing.T) {
	u := User{ID: 42, Login: "newname", Declared: []string{"declared@old.test"}}
	var commits []Commit
	add := func(name, email string) {
		s := Sig{Name: name, Email: email}
		commits = append(commits, Commit{SHA: fmt.Sprint(len(commits)), Author: s, Committer: s})
	}
	add("oldname", "42+oldname@users.noreply.github.com")
	add("oldname", "me@mail.test")
	add("Real Name", "me@mail.test")
	add("newname@laptop", "nope")
	add("Declared", "declared@old.test")
	mine := len(commits)
	add("oldname", "99+oldname@users.noreply.github.com") // someone who took the freed name
	add("root", "x@other.test")
	add("dependabot[bot]", "1+dependabot[bot]@users.noreply.github.com")
	links := linkIdentities(u, commits)
	for i, c := range commits {
		if got := links[sigKey(c.Author)] != ""; got != (i < mine) {
			t.Errorf("%v: linked=%v", c.Author, got)
		}
	}
	if old := oldLogins(u, links); len(old) != 1 || old[0] != "oldname" {
		t.Errorf("old logins: %v", old)
	}
}

func TestFixKit(t *testing.T) {
	u, commits, n := demoData()
	r := analyse(u, commits, n)
	dir := t.TempDir()
	if err := writeFixKit(dir, u, r, false, false); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	exec.Command("git", "init", "-q", repo).Run()
	hookFile, _ := os.ReadFile(filepath.Join(dir, "pre-commit"))
	os.MkdirAll(filepath.Join(repo, ".git/hooks"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git/hooks/pre-commit"), hookFile, 0o755)
	try := func(email string) error {
		return exec.Command("git", "-C", repo, "-c", "user.name=x", "-c", "user.email="+email, "commit", "--allow-empty", "-m", "x").Run()
	}
	os.Unsetenv("GIT_AUTHOR_EMAIL")
	if try("me@real.test") == nil {
		t.Error("hook let a real email through")
	}
	if err := try("1001+pixel-heron@users.noreply.github.com"); err != nil {
		t.Error("hook blocked noreply:", err)
	}
}

func TestRewriteToChosenEmail(t *testing.T) {
	if exec.Command("git", "filter-repo", "--version").Run() != nil {
		t.Skip("git-filter-repo not installed")
	}
	base := t.TempDir()
	src := filepath.Join(base, "proj")
	git := func(dir string, env []string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return string(out)
	}
	as := func(name, email string) []string {
		return []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
	}
	os.Mkdir(src, 0o755)
	git(src, nil, "init", "-q")
	git(src, as("old", "42+old@users.noreply.github.com"), "commit", "-q", "--allow-empty", "-m", "1")
	git(src, as("old", "Old@Mail.test"), "commit", "-q", "--allow-empty", "-m", "2 by old@mail.test from /home/tris, keep threshold and nope", "--date", "2025-01-01T10:00:00+0100")
	git(src, as("me@host", "nope"), "commit", "-q", "--allow-empty", "-m", "3")
	git(src, as("bob", "bob@other.test"), "commit", "-q", "--allow-empty", "-m", "4")
	os.WriteFile(filepath.Join(src, "LICENSE"), []byte("Copyright Old@Mail.test, threshold"), 0o644)
	git(src, nil, "add", "LICENSE")
	git(src, as("old", "Old@Mail.test"), "commit", "-q", "-m", "license")
	git(src, nil, "branch", "side", "HEAD~2")
	git(src, nil, "tag", "v1", "HEAD~1")
	git(src, nil, "checkout", "-q", "--detach") // lets the test push to this repo
	head := git(src, nil, "rev-parse", "side")

	commits, n, err := collect([]Repo{{Name: "proj", CloneURL: "file://" + src}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	u := User{ID: 42, Login: "me", Public: "me@new.test"}
	kit := filepath.Join(t.TempDir(), "fix")
	if err := writeFixKit(kit, u, analyse(u, commits, n), true, true); err != nil {
		t.Fatal(err)
	}
	run := func(in string, args ...string) string {
		cmd := exec.Command("sh", append([]string{filepath.Join(kit, "rewrite.sh")}, args...)...)
		cmd.Env = append(os.Environ(), "GITTRAIL_BASE=file://"+base)
		cmd.Stdin = strings.NewReader(in)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("rewrite: %v\n%s", err, out)
		}
		return string(out)
	}
	run("")
	run("n\n", "--push")
	if git(src, nil, "rev-parse", "side") != head {
		t.Fatal("history changed without a yes")
	}
	git(src, as("bot", "bot@ci.test"), "branch", "late", "side") // someone pushes meanwhile
	if out := run("y\n", "--push"); !strings.Contains(out, "STOPPED") {
		t.Fatalf("overwrote a newer push:\n%s", out)
	}
	git(src, nil, "branch", "-D", "late")
	run("y\n", "--push")
	got := git(src, nil, "log", "--branches", "--tags", "--format=%an <%ae> %cn <%ce> %aI %cI")
	for _, bad := range []string{"old", "Mail.test", "nope", "host"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q survived:\n%s", bad, got)
		}
	}
	if strings.Contains(got, "+01:00") || !strings.Contains(got, "2025-01-01T09:00:00") {
		t.Errorf("dates not moved to UTC:\n%s", got)
	}
	branch := strings.TrimSpace(git(src, nil, "for-each-ref", "--format=%(refname)", "--exclude=refs/heads/side", "refs/heads"))
	if f := git(src, nil, "show", branch+":LICENSE"); f != "Copyright me@new.test, threshold" {
		t.Errorf("file not cleaned: %q", f)
	}
	if msg := git(src, nil, "log", "--branches", "--tags", "--format=%s"); !strings.Contains(msg, "2 by me@new.test from /home/user, keep threshold and nope") {
		t.Errorf("message not cleaned:\n%s", msg)
	}
	if !strings.Contains(got, "me <me@new.test>") || !strings.Contains(got, "bob <bob@other.test>") {
		t.Errorf("wrong identities:\n%s", got)
	}
}

func TestScanPicksAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/repos") {
			fmt.Fprint(w, "[]")
			return
		}
		if r.URL.Path == "/users/someone" {
			fmt.Fprint(w, `{"id":7,"login":"someone"}`)
			return
		}
		fmt.Fprint(w, `{"id":42,"login":"me"}`)
	}))
	defer srv.Close()
	oldOwner := ownerID
	ownerID = 0
	defer func() { ownerID = oldOwner }()
	oldBase, oldToken := apiBase, token
	apiBase, token = srv.URL, func() string { return "test" }
	defer func() { apiBase, token = oldBase, oldToken }()
	for _, login := range []string{"", "ME"} {
		if u, _, _, err := scan(login, "", "old, a@b.test", 1); err != nil || u.ID != 42 || len(u.Declared) != 2 {
			t.Error(login, u, err)
		}
	}
	token = func() string { return "" }
	if u, _, _, err := scan("someone", "", "", 1); err != nil || u.ID != 7 {
		t.Error("username without signing in:", u, err)
	}
	if _, _, _, err := scan("", "", "", 1); err == nil {
		t.Error("scanned without signing in")
	}
	ownerID = 42
	if u, _, _, err := scan("", "", "", 1); err != nil || u.ID != 42 {
		t.Error("owner had to sign in:", u, err)
	}
	if u, _, _, err := scan("someone", "", "", 1); err != nil || u.ID != 7 {
		t.Error("username did not override the owner:", u, err)
	}
}

func TestDeepNeedsSignIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/repos") {
			fmt.Fprint(w, "[]")
			return
		}
		fmt.Fprint(w, `{"id":7,"login":"someone"}`)
	}))
	defer srv.Close()
	oldBase, oldToken := apiBase, token
	defer func() { apiBase, token = oldBase, oldToken }()
	apiBase, token = srv.URL, func() string { return "" }
	out := filepath.Join(t.TempDir(), "r.html")
	if err := diagnostic([]string{"someone", "-o", out}); err != nil {
		t.Error("plain scan needed a sign-in:", err)
	}
	if err := findSensitive([]string{"word", "-user", "someone", "-o", out}); err != nil {
		t.Error("find-sensitive needed a sign-in:", err)
	}
	if err := diagnostic([]string{"someone", "-deep", "-o", out}); !errors.Is(err, errSignIn) {
		t.Error("deep scan ran without a sign-in:", err)
	}
	token = func() string { return "test" }
	if err := diagnostic([]string{"someone", "-deep", "-o", out}); err != nil {
		t.Error("signed-in deep scan:", err)
	}
	if _, _, err := account("../user"); err == nil {
		t.Error("accepted an invalid username")
	}
}

func TestParseArgs(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	email := fs.String("email", "", "")
	push := fs.Bool("push", false, "")
	got, err := parseArgs(fs, []string{"-push", "CtxtArc", "-email", "a@b.test"})
	if err != nil || got != "CtxtArc" || *email != "a@b.test" || !*push {
		t.Error(got, err, *email, *push)
	}
}

func TestFixesAndFiles(t *testing.T) {
	src := filepath.Join(t.TempDir(), "proj")
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.name=oldme", "-c", "user.email=me@mail.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	os.Mkdir(src, 0o755)
	run("init", "-q")
	os.WriteFile(filepath.Join(src, "LICENSE"), []byte("(c) OldMe"), 0o644)
	os.WriteFile(filepath.Join(src, "conf"), []byte("mail=me@mail.test"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "1")
	os.WriteFile(filepath.Join(src, "conf"), []byte("mail="), 0o644)
	run("commit", "-q", "-am", "2")
	repos := []Repo{{Name: "proj", CloneURL: "file://" + src}}
	commits, n, err := collect(repos, 1)
	if err != nil {
		t.Fatal(err)
	}
	s := Sig{Name: "oldme", Email: "42+oldme@users.noreply.github.com", When: commits[0].Author.When}
	commits = append(commits, Commit{Repo: "other", SHA: "x", Author: s, Committer: s})
	u := User{ID: 42, Login: "me"}
	r := analyse(u, commits, n)
	fixes := buildFixes(u, r, scanFiles(repos, traceTerms(r), 2), "me@mail.test", "OldMe")
	got := fmt.Sprintf("%+v", fixes)
	for _, want := range []string{"still signs new commits with me@mail.test", "on this computer is still called oldme", "Remove the email me@mail.test", "Remove the old username oldme",
		"proj (2) other (1)", "proj/LICENSE", "proj (older versions or other branches)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	u.Public = "me@mail.test"
	if got := fmt.Sprint(buildFixes(u, analyse(u, commits, n), nil, "me@mail.test", "")); strings.Contains(got, "me@mail.test signs") || strings.Contains(got, "Remove the email") {
		t.Errorf("chosen address flagged: %s", got)
	}
}

func TestFindSensitive(t *testing.T) {
	src := filepath.Join(t.TempDir(), "proj")
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", src, "-c", "user.name=x", "-c", "user.email=x@x.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	os.Mkdir(src, 0o755)
	run("init", "-q")
	os.WriteFile(filepath.Join(src, "é notes.txt"), []byte("a\nProject  Falcon lives\nproject falcon"), 0o644)
	os.WriteFile(filepath.Join(src, "prog"), []byte("\x00\x01/home/SecretName/x\x00"), 0o644)
	os.WriteFile(filepath.Join(src, "old"), []byte("key=a.b(c"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "met Jane Roe today")
	run("rm", "-q", "old")
	run("commit", "-q", "-m", "clean")
	list := filepath.Join(t.TempDir(), "w.txt")
	os.WriteFile(list, []byte("# mine\n\nPROJECT FALCON\n  jane roe \na.b(c\n-dash\nabsent\nX@x.test\nsecretname\n"), 0o644)
	words, err := loadWords(list)
	if err != nil || len(words) != 7 {
		t.Fatal(words, err)
	}
	got := map[string]string{}
	for _, r := range searchWords([]Repo{{Name: "proj", CloneURL: "file://" + src}}, words, 1) {
		got[r.Word] = fmt.Sprint(len(r.Files), len(r.Messages), len(r.Signatures), len(r.History))
		if r.Word == "PROJECT FALCON" && (r.Files[0].Path != "é notes.txt" || r.Files[0].Line != 3) {
			t.Error(r.Files)
		}
	}
	want := map[string]string{"PROJECT FALCON": "1 0 0 1", "jane roe": "0 1 0 0", "a.b(c": "0 0 0 2", "-dash": "0 0 0 0", "absent": "0 0 0 0", "X@x.test": "0 0 2 0", "secretname": "1 0 0 1"}
	for w := range want {
		if got[w] != want[w] {
			t.Errorf("%q: got %s, want %s", w, got[w], want[w])
		}
	}
}
