package provider

import (
	"context"
	"sync"
)

// branchLocks lets one commit at a time go to each branch, as Bitbucket answers a commit made while
// another to its branch is in progress with a 500. Its zero value is ready to use.
type branchLocks struct {
	// held holds a channel per branchKey, which holds a value while a commit to that branch is made.
	held sync.Map
}

// branchKey names a branch of a repository in a workspace.
type branchKey struct {
	workspace  string
	repository string
	branch     string
}

// lock waits until no other commit to the branch is in progress, or until ctx ends, and returns the
// function that lets the next commit go.
func (l *branchLocks) lock(ctx context.Context, key branchKey) (func(), error) {
	value, _ := l.held.LoadOrStore(key, make(chan struct{}, 1))
	held, _ := value.(chan struct{})

	select {
	case held <- struct{}{}:
		return func() { <-held }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
