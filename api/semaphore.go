// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
)

var (
	// ErrSemaphoreLimit is returned when a semaphore is created with a limit
	// lower than 1.
	ErrSemaphoreLimit = errors.New("semaphore limit must be positive")
)

// Semaphore allows up to Limit holders to share a resource at the same time,
// and gives every holder a unique slot index in the range [0, Limit).
//
// It is built on top of the variable lock primitive: each slot is a variable
// at "<prefix>/<index>" holding a regular lock. Acquiring the semaphore means
// acquiring the lock on the first free slot. Because the Nomad servers enforce
// that each slot has at most one holder, two holders can never share an index.
// When a holder stops renewing its lock, the servers release it after the TTL
// and lock delay expire, so the index is reused by the next contender, such as
// a replacement allocation.
//
// All contenders must agree on the prefix and the limit. Semaphore implements
// the Locker interface, so it can be used with a LockLeaser.
//
// Important: It will be on the user to remove the slot variables created for
// the semaphore.
type Semaphore struct {
	c        *Client
	variable Variable
	limit    int
	ttl      time.Duration
	opts     []LocksOption

	mu    sync.Mutex
	held  *Locks
	index int

	WriteOptions
}

// Semaphore returns a new handle on a semaphore. The variable's path is used
// as the prefix for the slot variables and its lock, if set, is used as the
// template for the lock of every slot. Items in the variable are written to
// the slot when it is acquired.
func (c *Client) Semaphore(wo WriteOptions, v Variable, limit int, opts ...LocksOption) (*Semaphore, error) {
	v.Path = cleanPathString(v.Path)
	if v.Path == "" {
		return nil, LockNoPathErr
	}

	if limit < 1 {
		return nil, ErrSemaphoreLimit
	}

	lock := VariableLock{
		TTL:       DefaultLockTTL.String(),
		LockDelay: DefaultLockDelay.String(),
	}
	if v.Lock != nil {
		if v.Lock.TTL != "" {
			lock.TTL = v.Lock.TTL
		}
		if v.Lock.LockDelay != "" {
			lock.LockDelay = v.Lock.LockDelay
		}
	}
	v.Lock = &lock

	ttl, err := time.ParseDuration(lock.TTL)
	if err != nil {
		return nil, err
	}

	return &Semaphore{
		c:            c,
		variable:     v,
		limit:        limit,
		ttl:          ttl,
		opts:         opts,
		index:        -1,
		WriteOptions: wo,
	}, nil
}

// Acquire tries to acquire the lock of each slot, starting at index 0, and
// stops at the first one that succeeds. It returns the path of the slot
// variable holding the lock, or ErrLockConflict if every slot is held.
//
// If a slot is already held, Acquire reacquires that same slot using its
// lock ID, so a handle never holds more than one slot.
func (s *Semaphore) Acquire(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.held != nil {
		path, err := s.held.Acquire(ctx)
		if err == nil {
			return path, nil
		}

		// Keep the lock ID on any error other than a conflict, otherwise the
		// slot could not be renewed or released until it expires.
		if !errors.Is(err, ErrLockConflict) {
			return "", err
		}

		s.held = nil
		s.index = -1
	}

	for i := range s.limit {
		slot := s.variable.Copy()
		slot.Path = s.slotPath(i)
		slot.Lock = &VariableLock{
			TTL:       s.variable.Lock.TTL,
			LockDelay: s.variable.Lock.LockDelay,
		}

		l, err := s.c.Locks(s.WriteOptions, *slot, s.opts...)
		if err != nil {
			return "", err
		}

		path, err := l.Acquire(ctx)
		if err == nil {
			s.held = l
			s.index = i
			return path, nil
		}

		if !errors.Is(err, ErrLockConflict) {
			return "", err
		}
	}

	return "", fmt.Errorf("all %d semaphore slots are held: %w", s.limit, ErrLockConflict)
}

// Renew extends the TTL of the lock on the held slot. If the slot is no
// longer held, it returns ErrLockConflict and the index is reset.
func (s *Semaphore) Renew(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.held == nil {
		return fmt.Errorf("renew conflict %w", ErrLockConflict)
	}

	err := s.held.Renew(ctx)
	if errors.Is(err, ErrLockConflict) {
		s.held = nil
		s.index = -1
	}

	return err
}

// Release releases the lock on the held slot so another contender can use it
// right away. In case no slot is held, it returns ErrLockConflict.
func (s *Semaphore) Release(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.held == nil {
		return fmt.Errorf("release conflict %w", ErrLockConflict)
	}

	// The slot is dropped even if the call fails, the servers will release
	// the lock once its TTL and delay expire.
	err := s.held.Release(ctx)
	s.held = nil
	s.index = -1

	return err
}

// LockTTL returns the TTL used for the lock of every slot.
func (s *Semaphore) LockTTL() time.Duration {
	return s.ttl
}

// Index returns the index of the held slot, or -1 if no slot is held.
func (s *Semaphore) Index() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.index
}

// Limit returns the maximum number of holders of the semaphore.
func (s *Semaphore) Limit() int {
	return s.limit
}

func (s *Semaphore) slotPath(i int) string {
	return s.variable.Path + "/" + strconv.Itoa(i)
}
