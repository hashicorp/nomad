// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"testing"

	"github.com/hashicorp/nomad/api/internal/testutil"
	"github.com/shoenig/test/must"
)

func TestSemaphore_AcquireReleaseReuse(t *testing.T) {
	testutil.Parallel(t)

	c, s := makeClient(t, nil, nil)
	defer s.Stop()

	ctx := context.Background()
	v := Variable{Path: "semaphore/test"}

	newSem := func() *Semaphore {
		sem, err := c.Semaphore(WriteOptions{}, v, 2)
		must.NoError(t, err)
		return sem
	}

	sem0, sem1, sem2 := newSem(), newSem(), newSem()
	must.Eq(t, -1, sem0.Index())

	path, err := sem0.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/test/0", path)
	must.Eq(t, 0, sem0.Index())

	path, err = sem1.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/test/1", path)
	must.Eq(t, 1, sem1.Index())

	// Every slot is held, a third contender must wait.
	_, err = sem2.Acquire(ctx)
	must.ErrorIs(t, err, ErrLockConflict)
	must.Eq(t, -1, sem2.Index())

	must.NoError(t, sem0.Renew(ctx))

	// Releasing a slot frees its index for the next contender.
	must.NoError(t, sem0.Release(ctx))
	must.Eq(t, -1, sem0.Index())
	must.ErrorIs(t, sem0.Renew(ctx), ErrLockConflict)

	path, err = sem2.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/test/0", path)
	must.Eq(t, 0, sem2.Index())

	must.NoError(t, sem1.Release(ctx))
	must.NoError(t, sem2.Release(ctx))
}

func TestSemaphore_AcquireTwiceKeepsSlot(t *testing.T) {
	testutil.Parallel(t)

	c, s := makeClient(t, nil, nil)
	defer s.Stop()

	ctx := context.Background()
	v := Variable{Path: "semaphore/twice"}

	sem, err := c.Semaphore(WriteOptions{}, v, 2)
	must.NoError(t, err)
	other, err := c.Semaphore(WriteOptions{}, v, 2)
	must.NoError(t, err)

	path, err := sem.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/twice/0", path)

	// A second call must reacquire the held slot instead of taking another.
	path, err = sem.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/twice/0", path)
	must.Eq(t, 0, sem.Index())
	must.NoError(t, sem.Renew(ctx))

	path, err = other.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/twice/1", path)
	must.NoError(t, other.Release(ctx))

	// The original lock ID was kept, so the slot can still be released.
	must.NoError(t, sem.Release(ctx))
	path, err = other.Acquire(ctx)
	must.NoError(t, err)
	must.Eq(t, "semaphore/twice/0", path)
	must.NoError(t, other.Release(ctx))
}

func TestSemaphore_InvalidLimit(t *testing.T) {
	testutil.Parallel(t)

	c, err := NewClient(DefaultConfig())
	must.NoError(t, err)

	_, err = c.Semaphore(WriteOptions{}, Variable{Path: "semaphore/test"}, 0)
	must.ErrorIs(t, err, ErrSemaphoreLimit)
}
