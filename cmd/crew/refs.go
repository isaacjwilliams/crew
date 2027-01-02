package main

// Where a branch is and what a checkout has checked out, read from the files git keeps
// them in (gitrepository-layout(5)). A driver asks these all the time, and starting a git
// is most of what its answer costs.
//
// The files are read afresh each time, so crew sees a change as soon as a new git would.
// git still answers when they leave a doubt: a ref that stands for another, a damaged
// file, a repo git may refuse, a config that may include another file, or a clone that
// keeps its refs another way.

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// refFiles is where crew reads a checkout's refs, with what its HEAD and config hold: git
// may refuse to read a repo because of either.
type refFiles struct {
	common string // the clone's .git folder, which has the refs and which its worktrees share
	head   string // what the checkout's own HEAD holds
	config string // the config git reads there
}

// trustedFiles holds, by checkout, its refFiles when git last gave the answer crew found in them.
var trustedFiles sync.Map

// readRefs reads refs of the repo at checkout: with read, from its files, or with ask,
// from git. It uses the files only when git has given the same answer as they did, and
// HEAD and config haven't changed since. Otherwise it asks git.
func readRefs[T comparable](checkout string, read func(refFiles) (T, error), ask func() (T, error)) (T, error) {
	files, unread := refFilesOf(checkout)
	var found T
	if unread == nil {
		found, unread = read(files)
	}
	if last, ok := trustedFiles.Load(checkout); ok && unread == nil && last == files {
		return found, nil
	}
	answer, err := ask()
	if err == nil && unread == nil && answer == found {
		trustedFiles.Store(checkout, files)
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
		dir, named := strings.CutPrefix(link, "gitdir: ")
		if !named {
			return refFiles{}, fmt.Errorf("%s names no folder", gitDir)
		}
		gitDir = pathFrom(checkout, dir)
	}
	common := gitDir
	switch link, err := textOf(filepath.Join(gitDir, "commondir")); {
	case err == nil:
		common = pathFrom(gitDir, link)
	case !errors.Is(err, fs.ErrNotExist):
		return refFiles{}, err
	}
	for _, name := range []string{"objects", "refs"} { // git must be able to enter both
		if err := syscall.Access(filepath.Join(common, name), canEnter); err != nil {
			return refFiles{}, fmt.Errorf("%s in %s: %w", name, common, err)
		}
	}
	head, err := textOf(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return refFiles{}, err
	}
	config, err := configOf(filepath.Join(common, "config"), filepath.Join(gitDir, "config.worktree"))
	return refFiles{common, head, config}, err
}

// What access(2) can say of a folder: whether crew may use what's in it (X_OK), and
// whether it may list it (R_OK).
const canEnter, canList = 1, 4

// configOf is all the config git reads for a repo that keeps its own in the files at own:
// the environment's, the machine's and the user's come with it (git-config(1)). It fails
// when crew can't read it all, or it may send git to files crew doesn't read.
func configOf(own ...string) (string, error) {
	machines, err := machinesConfig()
	if err != nil {
		return "", err
	}
	var config strings.Builder
	for _, setting := range os.Environ() {
		if strings.HasPrefix(setting, "GIT_CONFIG") {
			fmt.Fprintln(&config, setting)
		}
	}
	for _, name := range slices.Concat([]string{machines}, usersConfigs(), own) {
		text, err := fileAt(name, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&config, "%s\n%s\n", name, text)
	}
	lower := strings.ToLower(config.String())
	for _, setting := range leadsElsewhere {
		if strings.Contains(lower, setting) {
			return "", fmt.Errorf("git's config has %q, which may lead to files crew doesn't read", setting)
		}
	}
	return config.String(), nil
}

// leadsElsewhere is how a config may send git to other files. A config that only mentions
// one, in a comment say, goes to git too, which costs no more than the git.
var leadsElsewhere = []string{
	"[include",                   // an include in a file: git allows no other spelling of its section
	"include.path", "includeif.", // one in the environment
	"refstorage", // refs kept in a reftable, or in another folder
}

// machinesConfig is askForMachinesConfig's answer, asked for once in each process.
var machinesConfig = sync.OnceValues(askForMachinesConfig)

// askForMachinesConfig asks git which file it reads for the whole machine: each git is
// built with its own place for it, Homebrew's under Homebrew's folder. It's "" when git
// reads none. A git before 2.42 can't say, so crew asks that one for every ref.
func askForMachinesConfig() (string, error) {
	name, err := git("/", "var", "GIT_CONFIG_SYSTEM")
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 { // GIT_CONFIG_NOSYSTEM is set
		return "", nil
	}
	return name, err
}

// usersConfigs is where git looks for the user's config.
func usersConfigs() []string {
	if name, set := os.LookupEnv("GIT_CONFIG_GLOBAL"); set {
		return []string{name}
	}
	home := os.Getenv("HOME")
	configHome := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
	return []string{filepath.Join(configHome, "git", "config"), filepath.Join(home, ".gitconfig")}
}

// commitAt is the commit that ref, a branch or origin's copy of one, is at. It fails with
// fs.ErrNotExist when there's no such ref, and with another error when only git can tell.
func (f refFiles) commitAt(ref string) (string, error) {
	if !isRefName(ref) || strings.HasSuffix(ref, ".lock") { // a ref's lock is a file beside it
		return "", fmt.Errorf("%q names no ref", ref)
	}
	// git may leave out a ref in a folder it can't list.
	for folder := path.Dir(ref); folder != "."; folder = path.Dir(folder) {
		err := syscall.Access(filepath.Join(f.common, filepath.FromSlash(folder)), canList)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%s: %w", folder, err)
		}
	}
	return ownOrPacked(
		func() (string, error) { return textOf(filepath.Join(f.common, filepath.FromSlash(ref))) },
		func() (string, error) { return f.packedAt(ref) })
}

// ownOrPacked is the commit in a ref's own file, which own reads, or else the one that
// packed reads from packed-refs. git packs a ref before it removes the ref's own file, so
// reading them in this order never misses one. packed-refs is read for a ref with its own
// file too, since git may refuse the repo when it's damaged.
func ownOrPacked(own, packed func() (string, error)) (string, error) {
	text, err := own()
	inPack, unread := packed()
	switch {
	case unread != nil:
		return "", unread
	case err == nil:
		return asCommit(text)
	case errors.Is(err, fs.ErrNotExist) && inPack != "":
		return asCommit(inPack)
	}
	return "", err
}

// packedAt is the commit that packed-refs has ref at, or "" when it doesn't have it. It
// fails when git may refuse the file, over whichever line.
func (f refFiles) packedAt(ref string) (string, error) {
	packed, err := fileAt(filepath.Join(f.common, "packed-refs"), 0)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	// A header that's cut short or spelled otherwise stays, and is damage like any such line.
	if header, refs, whole := strings.Cut(packed, "\n"); whole && strings.HasPrefix(header, "# pack-refs with: ") {
		packed = refs
	}
	commit, last, afterRef := "", "", false
	for line := range strings.Lines(packed) {
		line, whole := strings.CutSuffix(line, "\n")
		sha, name, _ := strings.Cut(line, " ")
		tagged, ofTag := strings.CutPrefix(line, "^") // the commit that the tag in the line before is of
		switch {
		// git searches the file by name, and may miss a ref that's out of order.
		case whole && isSHA(sha) && isRefName(name) && name > last:
			if name == ref {
				commit = sha
			}
			last, afterRef = name, true
		case whole && ofTag && isSHA(tagged) && afterRef:
			afterRef = false
		default:
			return "", errors.New("packed-refs is damaged")
		}
	}
	return commit, nil
}

// isRefName says whether name is a path under refs, with no "..", empty part or zero byte
// in it. git may refuse a packed-refs with any other name.
func isRefName(name string) bool {
	return strings.HasPrefix(name, "refs/") && path.Clean(name) == name && !strings.Contains(name, "\x00")
}

// isSHA says whether text is a full SHA. packed-refs can hold thousands, for which
// matching fullSHA is slow.
func isSHA(text string) bool { return len(text) == 40 && strings.Trim(text, "0123456789abcdef") == "" }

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
	if !isSHA(text) || strings.Trim(text, "0") == "" {
		return "", fmt.Errorf("%q is no commit", text)
	}
	return text, nil
}

// textOf is what the file called name holds, without its last newline. It fails on a
// symbolic link, since git may take one in a ref's place for the ref it points at.
func textOf(name string) (string, error) {
	text, err := fileAt(name, syscall.O_NOFOLLOW)
	return strings.TrimSuffix(text, "\n"), err
}

// fileAt is what the file called name holds, opened with flags too. It fails at once on a
// pipe or anything else that's no regular file, whose reader may wait for good: crew
// stops a git that waits, but not a read of its own.
func fileAt(name string, flags int) (string, error) {
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|flags, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is no regular file", name)
	}
	text, err := io.ReadAll(file)
	return string(text), err
}

// pathFrom is where name leads from dir, as in a path that one of git's files gives.
func pathFrom(dir, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(dir, name)
}
