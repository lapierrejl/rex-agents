// Package lock serialises work across processes with advisory file locks,
// which the kernel releases if the holder dies.
package lock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrHeld is TryLock's answer when another holder has the lock.
var ErrHeld = errors.New("lock is held")

// Files locks by name with one file per name under Dir.
type Files struct {
	Dir string
	// Poll is how often a waiting caller retries.
	Poll time.Duration
}

func (f Files) path(name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(f.Dir, hex.EncodeToString(sum[:8])+".lock")
}

// TryLock takes the named lock if it is free and never waits: ErrHeld says
// another holder has it. The kernel releases it if the holder dies.
func (f Files) TryLock(name string) (func(), error) {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(f.path(name), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %q", ErrHeld, name)
		}
		return nil, fmt.Errorf("lock %q: %w", name, err)
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

// Lock waits for the named lock or ctx, and returns the function that
// releases it. Names are hashed into file names, so any text is a valid name.
func (f Files) Lock(ctx context.Context, name string) (func(), error) {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(f.path(name), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = file.Close()
			return nil, fmt.Errorf("lock %q: %w", name, err)
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, fmt.Errorf("waiting for lock %q: %w", name, ctx.Err())
		case <-time.After(f.Poll):
		}
	}
}
