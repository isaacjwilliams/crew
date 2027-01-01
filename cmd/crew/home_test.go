package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What crew keeps of a failed git command is the last 30 lines it printed, or the
// failure's own words when it printed nothing.
func TestWhatGitSaidKeepsItsLast30Lines(t *testing.T) {
	var lines []string
	for n := 1; n <= 40; n++ {
		lines = append(lines, fmt.Sprintf("line %d", n))
	}
	failed := errors.New("exit status 1")
	if got, want := whatGitSaid(strings.Join(lines, "\n")+"\n", failed), strings.Join(lines[10:], "\n"); got != want {
		t.Errorf("whatGitSaid of 40 lines gave\n%s\nwant the last 30:\n%s", got, want)
	}
	if got := whatGitSaid("\n", failed); got != "exit status 1" {
		t.Errorf("whatGitSaid of no output = %q; want the failure's own words, %q", got, "exit status 1")
	}
}

func TestSlugFor(t *testing.T) {
	for _, c := range []struct{ origin, want string }{
		{"git@github.com:Ninja-Master-Software/pr_evidence.git", "ninja-master-software-pr-evidence"},
		{"https://github.com/isaacjwilliams/crew.git", "isaacjwilliams-crew"},
		{"https://github.com/isaacjwilliams/crew/", "isaacjwilliams-crew"},
		{"ssh://git@github.com/owner/name", "owner-name"},
		{"/srv/git/owner/name.git", "owner-name"},
	} {
		repo := t.TempDir()
		runIn(t, repo, "git", "init", "-q")
		runIn(t, repo, "git", "remote", "add", "origin", c.origin)
		if got := slugFor(repo); got != c.want {
			t.Errorf("slugFor with origin %s is %q, want %q", c.origin, got, c.want)
		}
	}
}

// With log.showSignature on, git log writes what it makes of each commit's signature
// among the lines crew reads.
func TestGitLogsNoSignaturesWhateverTheConfigSays(t *testing.T) {
	repo := t.TempDir()
	runIn(t, repo, "git", "init", "-q")
	runIn(t, repo, "git", "config", "log.showSignature", "true")
	cmd := exec.Command("git", "-C", repo, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(`tree ` + gitOut(t, repo, "write-tree") + `
author t <t@t> 0 +0000
committer t <t@t> 0 +0000
gpgsig -----BEGIN SSH SIGNATURE-----
 none
 -----END SSH SIGNATURE-----

signed
`)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	signed := strings.TrimSpace(string(out))
	if got, err := git(repo, "log", "--format=%H", signed); got != signed || err != nil {
		t.Errorf("git log of a signed commit gives %q, %v; want only %q", got, err, signed)
	}
}

func TestUncommittedListsUntrackedFilesWhateverTheConfigSays(t *testing.T) {
	repo := t.TempDir()
	runIn(t, repo, "git", "init", "-q")
	runIn(t, repo, "git", "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(repo, "left.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := uncommitted(repo); got != "?? left.txt" || err != nil {
		t.Errorf("uncommitted = %q, %v; want %q", got, err, "?? left.txt")
	}
}

func TestOwnRepo(t *testing.T) {
	for _, c := range []struct {
		name, fails string
		dir         func(t *testing.T) string
	}{
		{"the top of a repository", "", func(t *testing.T) string {
			dir := t.TempDir()
			runIn(t, dir, "git", "init", "-q")
			return dir
		}},
		{"a symlink to the top of a repository", "", func(t *testing.T) string {
			dir, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
			runIn(t, dir, "git", "init", "-q")
			if err := os.Symlink(dir, link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
		{"a directory that isn't a repository", "isn't a git repo that git can read: fatal:", func(t *testing.T) string {
			return t.TempDir()
		}},
		{"a directory inside another repository", "isn't its own git repo: git takes it as part of", func(t *testing.T) string {
			parent := t.TempDir()
			runIn(t, parent, "git", "init", "-q")
			dir := filepath.Join(parent, "dir")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{"a symlink to a directory inside another repository", "isn't its own git repo: git takes it as part of", func(t *testing.T) string {
			parent, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
			runIn(t, parent, "git", "init", "-q")
			if err := os.Mkdir(filepath.Join(parent, "dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(parent, "dir"), link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := ownRepo(c.dir(t))
			if c.fails == "" && err != nil {
				t.Errorf("ownRepo = %v, want nil", err)
			}
			if c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails)) {
				t.Errorf("ownRepo = %v, want it to fail with %q", err, c.fails)
			}
		})
	}
}
