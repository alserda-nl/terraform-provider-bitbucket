package provider

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBranchLocks_LetOneCommitAtATimeGoToABranch(t *testing.T) {
	var locks branchLocks
	main := branchKey{
		workspace:  "acme",
		repository: "website",
		branch:     "main",
	}
	unlock, err := locks.lock(t.Context(), main)
	require.NoError(t, err)

	// Another branch of the repository is free.
	develop := branchKey{
		workspace:  "acme",
		repository: "website",
		branch:     "develop",
	}
	unlockDevelop, err := locks.lock(t.Context(), develop)
	require.NoError(t, err)
	unlockDevelop()

	// The same branch waits, here until its context ends.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err = locks.lock(ctx, main)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// Once the first commit is made, the branch takes the next.
	unlock()
	unlockNext, err := locks.lock(t.Context(), main)
	require.NoError(t, err)
	unlockNext()
}
