// Package usage maintains shared physical S3 byte totals. They are estimates
// between full reconciliations; PostgreSQL/S3 do not share a transaction.
package usage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/razzie-cloud/files/internal/storage"
	"github.com/razzie-cloud/files/internal/store"
)

type Meter struct{ Repo *store.Store }

func (m *Meter) Wrap(c store.Connection, d store.Directory, fs storage.FS) storage.FS {
	return &measured{FS: fs, meter: m, connection: c, directory: d}
}

type measured struct {
	storage.FS
	meter      *Meter
	connection store.Connection
	directory  store.Directory
}

func (f *measured) mutate(ctx context.Context, keys []string, operation func() error) error {
	bucket := store.SizeBucket(f.connection, f.directory.Bucket)
	prefix := f.connection.StoragePrefix(f.directory.Owner, f.directory.Prefix)
	if err := f.meter.Repo.EnsureSize(ctx, bucket, prefix); err != nil {
		return err
	}
	physicalKeys := make([]string, 0, len(keys))
	for _, key := range keys {
		physicalKeys = append(physicalKeys, f.PhysicalKey(key))
	}
	conn, unlock, err := f.meter.Repo.SizeWriteLock(ctx, bucket, physicalKeys)
	if err != nil {
		return err
	}
	defer unlock()
	sizer, ok := f.FS.(storage.PhysicalSizer)
	if !ok {
		return errors.New("physical size measurement unavailable")
	}
	before := make([]int64, len(keys))
	known := true
	measure := func(ctx context.Context, key string) int64 {
		n, err := sizer.PhysicalSize(ctx, key)
		if errors.Is(err, storage.ErrNotFound) {
			return 0
		}
		if err != nil || n < 0 {
			known = false
		}
		return n
	}
	for i, key := range keys {
		before[i] = measure(ctx, key)
	}
	err = operation()
	// S3 may have committed even when the caller disconnected. Finish accounting
	// with a bounded independent context, retaining the original operation result.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	changes := make([]store.SizeChange, 0, len(keys))
	for i, key := range keys {
		changes = append(changes, store.SizeChange{Key: f.PhysicalKey(key), Delta: measure(cleanup, key) - before[i]})
	}
	if accountingErr := store.FinishSizeWrite(cleanup, conn, bucket, changes, known); accountingErr != nil {
		slog.Warn("Directory size update failed", "event", "directory_size.update_failed")
		// A failed transaction must not undo or misreport an acknowledged S3 write.
		_ = store.FinishSizeWrite(cleanup, conn, bucket, nil, false)
	}
	return err
}

func (f *measured) Put(ctx context.Context, key string, in io.Reader) error {
	return f.mutate(ctx, []string{key}, func() error { return f.FS.Put(ctx, key, in) })
}
func (f *measured) Remove(ctx context.Context, key string, directory bool) error {
	keys := []string{key}
	if directory {
		keys = nil
	} // S3 directory markers use zero bytes.
	return f.mutate(ctx, keys, func() error { return f.FS.Remove(ctx, key, directory) })
}
func (f *measured) Mkdir(ctx context.Context, key string) error {
	return f.mutate(ctx, nil, func() error { return f.FS.Mkdir(ctx, key) })
}
func (f *measured) Move(ctx context.Context, source, destination string) error {
	return f.mutate(ctx, []string{source, destination}, func() error { return f.FS.Move(ctx, source, destination) })
}
