// Package usage maintains shared physical S3 byte totals. They are estimates
// between full reconciliations; PostgreSQL/S3 do not share a transaction.
package usage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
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

func (f *measured) mutate(ctx context.Context, keys []string, operation func(*store.QuotaWrite, []int64) error) error {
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
	quota, err := store.BeginQuotaWrite(ctx, conn, bucket, physicalKeys)
	if err != nil {
		return err
	}
	if !known && len(keys) == 2 && len(quota.Scopes) > 0 {
		_ = store.FinishQuotaWrite(ctx, conn, bucket, nil, false, quota.ID)
		return store.ErrQuotaPending
	}
	err = operation(quota, before)
	if len(quota.Scopes) > 0 && err != nil && !errors.Is(err, store.ErrQuota) && !errors.Is(err, store.ErrUserQuota) && !errors.Is(err, store.ErrQuotaPending) {
		known = false
	}
	// S3 may have committed even when the caller disconnected. Finish accounting
	// with a bounded independent context, retaining the original operation result.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	changes := make([]store.SizeChange, 0, len(keys))
	for i, key := range keys {
		changes = append(changes, store.SizeChange{Key: f.PhysicalKey(key), Delta: measure(cleanup, key) - before[i]})
	}
	if accountingErr := store.FinishQuotaWrite(cleanup, conn, bucket, changes, known, quota.ID); accountingErr != nil {
		slog.Warn("Directory size update failed", "event", "directory_size.update_failed")
		// A failed transaction must not undo or misreport an acknowledged S3 write.
		_ = store.FinishSizeWrite(cleanup, conn, bucket, nil, false)
	}
	return err
}

func (f *measured) Put(ctx context.Context, key string, in io.Reader) error {
	return f.mutate(ctx, []string{key}, func(w *store.QuotaWrite, before []int64) error {
		if len(w.Scopes) == 0 {
			return f.FS.Put(ctx, key, in)
		}
		sizer, ok := f.FS.(storage.UploadSizer)
		if !ok {
			return errors.New("upload size calculation unavailable")
		}
		// Reserve in small windows to avoid a SQL transaction for every reader
		// buffer. Near the limit, retry with the exact required growth.
		var reserved int64
		reserve := func(growth int64) error {
			return w.Reserve(ctx, []store.SizeChange{{Key: f.PhysicalKey(key), Delta: growth}})
		}
		r := &quotaReader{Reader: in, reserve: func(n int64) error {
			growth := sizer.StoredUploadSize(n) - before[0]
			if growth <= reserved {
				return nil
			}
			ahead := growth
			if growth <= math.MaxInt64-(1<<20) {
				ahead = (growth + (1 << 20) - 1) / (1 << 20) * (1 << 20)
			}
			err := reserve(ahead)
			if ahead != growth && (errors.Is(err, store.ErrQuota) || errors.Is(err, store.ErrUserQuota)) {
				ahead = growth
				err = reserve(growth)
			}
			if err == nil {
				reserved = ahead
			}
			return err
		}}
		if err := r.reserve(0); err != nil {
			return err
		}
		err := f.FS.Put(ctx, key, r)
		// S3 adapters may wrap reader errors; retain the actionable quota error.
		if r.err != nil {
			return r.err
		}
		return err
	})
}

type quotaReader struct {
	io.Reader
	total   int64
	reserve func(int64) error
	err     error
}

func (r *quotaReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.Reader.Read(p)
	if n > 0 {
		if e := r.reserve(r.total + int64(n)); e != nil {
			r.err = e
			return 0, e
		}
		r.total += int64(n)
	}
	return n, err
}

func (f *measured) Remove(ctx context.Context, key string, directory bool) error {
	keys := []string{key}
	if directory {
		keys = nil
	}
	return f.mutate(ctx, keys, func(*store.QuotaWrite, []int64) error { return f.FS.Remove(ctx, key, directory) })
}
func (f *measured) Mkdir(ctx context.Context, key string) error {
	return f.mutate(ctx, nil, func(*store.QuotaWrite, []int64) error { return f.FS.Mkdir(ctx, key) })
}
func (f *measured) Move(ctx context.Context, source, destination string) error {
	return f.mutate(ctx, []string{source, destination}, func(w *store.QuotaWrite, before []int64) error {
		// Copy/delete can leave both objects. Reserve the entire destination until
		// source removal is confirmed, even when the successful net change is zero.
		if err := w.Reserve(ctx, []store.SizeChange{{Key: f.PhysicalKey(destination), Delta: before[0]}}); err != nil {
			return err
		}
		return f.FS.Move(ctx, source, destination)
	})
}
