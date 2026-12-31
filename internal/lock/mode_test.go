//go:build unix

package lock

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLockFilesAreOwnerOnly(t *testing.T) {
	for name, take := range map[string]func(Files) (func(), error){
		"Lock":    func(f Files) (func(), error) { return f.Lock(context.Background(), "a") },
		"TryLock": func(f Files) (func(), error) { return f.TryLock("a") },
	} {
		t.Run(name, func(t *testing.T) {
			f := Files{Dir: filepath.Join(t.TempDir(), "state", "locks"), Poll: time.Millisecond}
			unlock, err := take(f)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			for _, path := range []string{filepath.Dir(f.Dir), f.Dir, f.path("a")} {
				fi, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if fi.Mode().Perm()&0o077 != 0 {
					t.Errorf("%s is %v", path, fi.Mode())
				}
			}
		})
	}
}
