package main

import (
	"errors"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// checkConcluded checks a spike's return: it has a conclusion, and origin, as
// last fetched, has no branch for the spike, whose code is thrown away. crew
// can't tell of a push while origin is out of reach, and takes the return.
func checkConcluded(d driver, _ []Record, r worker.Concluded) error {
	var errs []error
	if oneLine(r.Conclusion) == "" {
		errs = append(errs, errors.New("it gives no conclusion (conclusion)"))
	}
	branch := d.task.Branch()
	_, there, err := tips(d.task.Worktree(), branch)
	if err != nil {
		errs = append(errs, err)
	}
	if there != "" {
		errs = append(errs, fmt.Errorf("origin has the spike's branch, %s, and a spike is never pushed: ask for it to be deleted there", branch))
	}
	return errors.Join(errs...)
}
