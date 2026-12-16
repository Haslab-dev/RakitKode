package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const digestMaxBytes = 4 * 1024 * 1024 // 4 MiB

// FileStateTracker tracks which files the session has Read (mtime + size +
// SHA-256 digest for files <= 4 MiB) so edit/write can enforce read-before-edit and staleness checks without false
// positives when a formatter or git hook rewrites identical bytes. It also
// provides per-file write mutexes so concurrent edits to the same path serialize.
type FileStateTracker struct {
	mu    sync.Mutex
	reads map[string]fileStamp
	locks map[string]*sync.Mutex
}

type fileStamp struct {
	mtime   time.Time
	size    int64
	digest  [32]byte
	hasHash bool
}

func NewFileStateTracker() *FileStateTracker {
	return &FileStateTracker{
		reads: make(map[string]fileStamp),
		locks: make(map[string]*sync.Mutex),
	}
}

func canonicalFileKey(path string) string {
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func fileContentDigest(path string, size int64) ([32]byte, bool) {
	var zero [32]byte
	if size > digestMaxBytes {
		return zero, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return zero, false
	}
	return sha256.Sum256(data), true
}

// AcquireFileLock acquires the per-file mutex for path and returns an unlock
// function, serializing concurrent read-modify-write tool calls on the same file.
func (t *FileStateTracker) AcquireFileLock(path string) func() {
	if t == nil || path == "" {
		return func() {}
	}
	key := canonicalFileKey(path)
	t.mu.Lock()
	if t.locks == nil {
		t.locks = make(map[string]*sync.Mutex)
	}
	fl, ok := t.locks[key]
	if !ok {
		fl = &sync.Mutex{}
		t.locks[key] = fl
	}
	t.mu.Unlock()

	fl.Lock()
	return fl.Unlock
}

// MarkRead records the file's current mtime, size, and SHA-256 digest (<= 4 MiB).
func (t *FileStateTracker) MarkRead(path string) {
	if t == nil {
		return
	}
	key := canonicalFileKey(path)
	fi, err := os.Stat(key)
	if err != nil {
		return
	}
	digest, hasHash := fileContentDigest(key, fi.Size())
	t.mu.Lock()
	t.reads[key] = fileStamp{
		mtime:   fi.ModTime(),
		size:    fi.Size(),
		digest:  digest,
		hasHash: hasHash,
	}
	t.mu.Unlock()
}

// MarkEdited refreshes the snapshot after a successful edit/write so the model
// does not need to re-Read the file it just changed.
func (t *FileStateTracker) MarkEdited(path string) {
	t.MarkRead(path)
}

// CheckFresh returns an error when the file has not been read or its content
// changed on disk since the last Read. If only mtime moved (e.g. formatter or
// git hook rewriting identical bytes), the SHA-256 digest still allows the edit.
func (t *FileStateTracker) CheckFresh(path string) error {
	if t == nil {
		return nil
	}
	key := canonicalFileKey(path)
	fi, err := os.Stat(key)
	if err != nil {
		return fmt.Errorf("file does not exist: %s", path)
	}
	t.mu.Lock()
	stamp, ok := t.reads[key]
	t.mu.Unlock()
	if !ok {
		return fmt.Errorf("File has not been read yet. Read it first before writing to it.")
	}
	if fi.ModTime().Equal(stamp.mtime) && fi.Size() == stamp.size {
		return nil
	}
	if stamp.hasHash {
		if curDigest, ok := fileContentDigest(key, fi.Size()); ok && curDigest == stamp.digest {
			return nil
		}
	}
	return fmt.Errorf("File has been modified since read, either by the user or by a linter. Read it again before attempting to edit it.")
}

type fileStateKey int

const fileStateCtxKey fileStateKey = iota + 100

// WithFileState attaches a session's read-state tracker to the tool context.
func WithFileState(ctx context.Context, t *FileStateTracker) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, fileStateCtxKey, t)
}

// FileStateFrom returns the session's FileStateTracker, or nil if absent.
func FileStateFrom(ctx context.Context) *FileStateTracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(fileStateCtxKey).(*FileStateTracker)
	return t
}
