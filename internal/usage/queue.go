package usage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/razzie-cloud/files/internal/secrets"
	"github.com/razzie-cloud/files/internal/storage"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
)

const ReconcileInterval = 24 * time.Hour

type Engine struct {
	Repo    *store.Store
	Secrets *secrets.Store
	Scanner storage.SizeScanner
	Client  *river.Client[pgx.Tx]
}

func New(pool *pgxpool.Pool, repo *store.Store, secrets *secrets.Store, scanner storage.SizeScanner) (*Engine, error) {
	e := &Engine{Repo: repo, Secrets: secrets, Scanner: scanner}
	workers := river.NewWorkers()
	river.AddWorker(workers, &scheduleWorker{engine: e})
	river.AddWorker(workers, &scanWorker{engine: e})
	river.AddWorker(workers, &quotaScanWorker{engine: e})
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Workers:    workers,
		Queues:     map[string]river.QueueConfig{"size_schedule": {MaxWorkers: 1}, "size_scan": {MaxWorkers: 2}},
		JobTimeout: 2 * time.Minute,
		// Upstream errors can include SQL parameters. Jobs and worker errors must
		// not disclose credentials, endpoints, bucket names or object paths.
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		PeriodicJobs: []*river.PeriodicJob{river.NewPeriodicJob(river.PeriodicInterval(time.Minute), func() (river.JobArgs, *river.InsertOpts) { return ScheduleArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})},
	})
	if err != nil {
		return nil, err
	}
	e.Client = client
	return e, nil
}

func unique(queue string) river.InsertOpts {
	return river.InsertOpts{Queue: queue, MaxAttempts: 8, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

type ScheduleArgs struct {
	Cursor string `json:"cursor"`
}

func (ScheduleArgs) Kind() string                 { return "schedule_directory_sizes" }
func (ScheduleArgs) InsertOpts() river.InsertOpts { return unique("size_schedule") }

type ScanArgs struct {
	Owner     string `json:"owner"`
	Directory string `json:"directory"`
}

func (ScanArgs) Kind() string                 { return "scan_directory_size" }
func (ScanArgs) InsertOpts() river.InsertOpts { return unique("size_scan") }

func due(v store.DirectorySize) bool {
	return !v.Bytes.Valid || !v.CheckedAt.Valid || !v.CheckedAt.Time.Add(ReconcileInterval).After(time.Now())
}

func (e *Engine) location(ctx context.Context, args ScanArgs) (store.Directory, store.Connection, error) {
	d, err := e.Repo.Directory(ctx, args.Owner, args.Directory)
	if err != nil {
		return d, store.Connection{}, err
	}
	c, err := e.Repo.Connection(ctx, d.Owner, d.ConnectionID)
	return d, c, err
}

type scheduleWorker struct {
	river.WorkerDefaults[ScheduleArgs]
	engine *Engine
}

func (w *scheduleWorker) Work(ctx context.Context, job *river.Job[ScheduleArgs]) error {
	err := w.engine.schedule(ctx, job.Args)
	if err != nil {
		slog.Warn("Directory size scheduling failed", "event", "directory_size.schedule_failed")
		return errors.New("directory size scheduling failed")
	}
	return nil
}
func (e *Engine) schedule(ctx context.Context, args ScheduleArgs) error {
	if args.Cursor == "" {
		targets, err := e.Repo.QuotaTargets(ctx)
		if err != nil {
			return err
		}
		for _, v := range targets {
			needed, err := e.Repo.QuotaNeedsScan(ctx, v)
			if err != nil {
				return err
			}
			if needed {
				if _, err = e.Client.Insert(ctx, QuotaScanArgs{Scope: v.ID}, nil); err != nil {
					return err
				}
			}
		}
	}
	dirs, err := e.Repo.SizeTargets(ctx, args.Cursor)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		c, err := e.Repo.Connection(ctx, d.Owner, d.ConnectionID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		bucket, prefix := store.SizeBucket(c, d.Bucket), c.StoragePrefix(d.Owner, d.Prefix)
		if err = e.Repo.EnsureSize(ctx, bucket, prefix); err != nil {
			return err
		}
		v, err := e.Repo.Size(ctx, bucket, prefix)
		if err != nil {
			return err
		}
		if due(v) {
			if _, err = e.Client.Insert(ctx, ScanArgs{Owner: d.Owner, Directory: d.ID}, nil); err != nil {
				return err
			}
		}
	}
	if len(dirs) == 200 {
		_, err = e.Client.Insert(ctx, ScheduleArgs{Cursor: dirs[len(dirs)-1].ID}, nil)
	}
	return err
}

type scanWorker struct {
	river.WorkerDefaults[ScanArgs]
	engine *Engine
}

func (*scanWorker) Timeout(*river.Job[ScanArgs]) time.Duration { return 30 * time.Minute }
func (w *scanWorker) Work(ctx context.Context, job *river.Job[ScanArgs]) error {
	err := w.engine.Reconcile(ctx, job.Args)
	if errors.Is(err, ErrChanged) {
		return river.JobSnooze(5 * time.Second)
	}
	if err != nil {
		slog.Warn("Directory size reconciliation failed", "event", "directory_size.scan_failed")
		return errors.New("directory size reconciliation failed")
	}
	return nil
}

var ErrChanged = errors.New("storage changed during directory size scan")

// Reconcile publishes only complete scans. The per-location lock suppresses
// duplicate S3 listings across mappings, retries and all Files replicas.
func (e *Engine) Reconcile(ctx context.Context, args ScanArgs) error {
	d, c, err := e.location(ctx, args)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	bucket, prefix := store.SizeBucket(c, d.Bucket), c.StoragePrefix(d.Owner, d.Prefix)
	unlock, err := e.Repo.Lock(ctx, "size-scan/"+bucket+"/"+prefix)
	if err != nil {
		return err
	}
	defer unlock()
	// Settings can change while waiting for another replica's scan.
	d, c, err = e.location(ctx, args)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if bucket != store.SizeBucket(c, d.Bucket) || prefix != c.StoragePrefix(d.Owner, d.Prefix) {
		return ErrChanged
	}
	if err = e.Repo.EnsureSize(ctx, bucket, prefix); err != nil {
		return err
	}
	v, err := e.Repo.Size(ctx, bucket, prefix)
	if err != nil || !due(v) {
		return err
	}
	var generation int64
	if err = e.Repo.DB.QueryRowContext(ctx, `SELECT generation FROM size_buckets WHERE id=$1`, bucket).Scan(&generation); err != nil {
		return err
	}
	credentials, err := e.Secrets.Get(ctx, c.Owner, c.SecretRef)
	if err != nil {
		return err
	}
	bytes, err := e.Scanner.StorageBytes(ctx, c, d, credentials)
	if err != nil {
		return err
	}
	conn, release, err := e.Repo.TrySizePublishLock(ctx, bucket)
	if err != nil {
		return err
	}
	if conn == nil {
		return ErrChanged
	}
	defer release()
	res, err := conn.ExecContext(ctx, `UPDATE directory_sizes SET bytes=$3,checked_at=clock_timestamp() WHERE bucket_id=$1 AND prefix=$2 AND (SELECT generation FROM size_buckets WHERE id=$1)=$4`, bucket, prefix, bytes, generation)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrChanged
	}
	return nil
}

// Job payloads contain only an internal scope ID, never paths or credentials.
type QuotaScanArgs struct {
	Scope string `json:"scope"`
}

func (QuotaScanArgs) Kind() string                 { return "scan_quota_size" }
func (QuotaScanArgs) InsertOpts() river.InsertOpts { return unique("size_scan") }

type quotaScanWorker struct {
	river.WorkerDefaults[QuotaScanArgs]
	engine *Engine
}

func (*quotaScanWorker) Timeout(*river.Job[QuotaScanArgs]) time.Duration { return 30 * time.Minute }
func (w *quotaScanWorker) Work(ctx context.Context, job *river.Job[QuotaScanArgs]) error {
	err := w.engine.ReconcileQuota(ctx, job.Args)
	if errors.Is(err, ErrChanged) {
		return river.JobSnooze(5 * time.Second)
	}
	if err != nil {
		slog.Warn("Quota size reconciliation failed", "event", "quota.scan_failed")
		return errors.New("quota size scan failed")
	}
	return nil
}

func (e *Engine) ReconcileQuota(ctx context.Context, args QuotaScanArgs) error {
	v, c, err := e.Repo.QuotaTarget(ctx, args.Scope)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	unlock, err := e.Repo.Lock(ctx, "size-scan/"+v.Bucket+"/"+v.Prefix)
	if err != nil {
		return err
	}
	defer unlock()
	needed, err := e.Repo.QuotaNeedsScan(ctx, v)
	if err != nil || !needed {
		return err
	}
	var generation int64
	if err = e.Repo.DB.QueryRowContext(ctx, `SELECT generation FROM size_buckets WHERE id=$1`, v.Bucket).Scan(&generation); err != nil {
		return err
	}
	credentials, err := e.Secrets.Get(ctx, c.Owner, c.SecretRef)
	if err != nil {
		return err
	}
	// The scope already contains the physical UUID prefix. Scan raw S3 bytes
	// without crypt or a mapping and without adding the UUID a second time.
	raw := c
	raw.UserIDPrefix = false
	d := store.Directory{Owner: c.Owner, Bucket: c.Bucket, Prefix: v.Prefix, EncryptionMode: "none"}
	bytes, err := e.Scanner.StorageBytes(ctx, raw, d, credentials)
	if err != nil {
		return err
	}
	conn, release, err := e.Repo.TrySizePublishLock(ctx, v.Bucket)
	if err != nil {
		return err
	}
	if conn == nil {
		return ErrChanged
	}
	defer release()
	_, current, err := e.Repo.QuotaTarget(ctx, args.Scope)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.Revision != c.Revision {
		return ErrChanged
	}
	err = store.PublishQuotaSize(ctx, conn, v, generation, bytes, c)
	if errors.Is(err, store.ErrConflict) {
		return ErrChanged
	}
	return err
}
