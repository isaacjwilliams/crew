package main

// Where a branch is and what a checkout has checked out, read from the files git keeps
// them in (gitrepository-layout(5)). A driver asks these all the time, and starting a git
// is most of what its answer costs.
//
// The files are read afresh each time, so crew sees a change as soon as a new git would.
// git still answers when they leave a doubt: a ref that stands for another, a damaged
// one, or a clone that keeps its refs another way.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// refFiles is where a checkout's branches are kept, and what the files said by which git
// decides whether it can read the repo, and how.
type refFiles struct {
	common string // the clone's .git folder, which its worktrees share
	head   string // the checkout's own HEAD
	config string // the clone's config, and the checkout's own
}

// agreed holds, by checkout, the refFiles from which crew last read what git did.
var agreed sync.Map

// readRefs is what read finds in the files of the repo at checkout, or ask's answer, from
// git. git answers until it has once agreed with the files, and again after the repo's
// HEAD or config changes, since it may refuse a repo whose files look fine. A change to
// a config file these include goes unseen here, but crew's next git in the repo meets it.
func readRefs[T comparable](checkout string, read func(refFiles) (T, error), ask func() (T, error)) (T, error) {
	files, unsure := refFilesOf(checkout)
	var found T
	if unsure == nil {
		found, unsure = read(files)
	}
	if last, ok := agreed.Load(checkout); ok && unsure == nil && last == files {
		return found, nil
	}
	answer, err := ask()
	if err == nil && unsure == nil && answer == found {
		agreed.Store(checkout, files)
	}
	return answer, err
}

// commitOf is the commit ref is at in repo, by the ref's full name. It fails as git does
// when there's no such ref.
func commitOf(repo, ref string) (string, error) {
	return readRefs(repo,
		func(files refFiles) (string, error) { return files.commitAt(ref) },
		func() (string, error) { return git(repo, "rev-parse", "--verify", ref) })
}

// refFilesOf finds the files of the repo at checkout, and fails when git may not read
// that repo there.
func refFilesOf(checkout string) (refFiles, error) {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_COMMON_DIR") != "" || os.Getenv("GIT_REFERENCE_BACKEND") != "" {
		return refFiles{}, errors.New("git reads the repo or the refs its environment names")
	}
	gitDir := filepath.Join(checkout, ".git")
	if link, err := textOf(gitDir); err == nil { // a worktree's .git is a file that names its folder
		gitDir = pathFrom(checkout, strings.TrimPrefix(link, "gitdir: "))
	}
	common := gitDir
	switch link, err := textOf(filepath.Join(gitDir, "commondir")); {
	case err == nil:
		common = pathFrom(gitDir, link)
	case !errors.Is(err, fs.ErrNotExist):
		return refFiles{}, err
	}
	if objects := filepath.Join(common, "objects"); !isDir(objects) { // git takes it for no repo
		return refFiles{}, fmt.Errorf("there's no folder %s", objects)
	}
	head, err := textOf(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return refFiles{}, err
	}
	files := refFiles{common: common, head: head}
	for _, config := range []string{filepath.Join(common, "config"), filepath.Join(gitDir, "config.worktree")} {
		text, err := textOf(config)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return refFiles{}, err
		}
		files.config += text + "\n"
	}
	// git sets this for a clone that keeps its refs in a reftable, or in another folder.
	if strings.Contains(strings.ToLower(files.config), "refstorage") {
		return refFiles{}, errors.New("the clone keeps its refs another way")
	}
	return files, nil
}

// commitAt is the commit that ref, a branch or origin's copy of one, is at. It fails with
// fs.ErrNotExist when there's no such ref, and with another error when only git can tell.
func (f refFiles) commitAt(ref string) (string, error) {
	// git allows no such name, and its file may be something else, such as a ref's lock.
	if path.Clean(ref) != ref || strings.HasSuffix(ref, ".lock") {
		return "", fmt.Errorf("%q names no ref", ref)
	}
	text, err := textOf(filepath.Join(f.common, filepath.FromSlash(ref)))
	if err == nil {
		return asCommit(text)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	// A ref with no file of its own may be packed. git packs a ref before it removes the
	// ref's file, so reading them in this order never misses one.
	packed, err := textOf(filepath.Join(f.common, "packed-refs"))
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(packed) {
		if commit, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " "); name == ref {
			return asCommit(commit)
		}
	}
	return "", fs.ErrNotExist
}

// checkedOut is the branch the checkout is on, or "" for a detached HEAD.
func (f refFiles) checkedOut() (string, error) {
	ref, onBranch := strings.CutPrefix(f.head, "ref: ")
	if !onBranch {
		_, err := asCommit(f.head)
		return "", err
	}
	// With no commit of its own, the branch may stand for another, which git would name,
	// or have a name git doesn't allow.
	if _, err := f.commitAt(ref); err != nil {
		return "", err
	}
	return strings.TrimPrefix(ref, "refs/heads/"), nil
}

// asCommit is text when it's a commit's full SHA. git takes one of all zeros for no commit.
func asCommit(text string) (string, error) {
	if !fullSHA.MatchString(text) || strings.Trim(text, "0") == "" {
		return "", fmt.Errorf("%q is no commit", text)
	}
	return text, nil
}

// textOf is what the file called name holds, without its last newline. It fails on a
// symbolic link, since git may take one in a ref's place for the ref it points at.
func textOf(name string) (string, error) {
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	text, err := io.ReadAll(file)
	return strings.TrimSuffix(string(text), "\n"), err
}

// pathFrom is where name leads from dir, as in a path that one of git's files gives.
func pathFrom(dir, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(dir, name)
}
