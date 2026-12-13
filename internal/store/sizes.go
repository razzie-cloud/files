package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
)

// SizeBucket identifies an S3 namespace, independently of saved credentials,
// connection IDs, access policies and encryption settings. AWS bucket names
// share a namespace within each partition; custom endpoints remain distinct.
func SizeBucket(c Connection, bucket string) string {
	endpoint := strings.TrimRight(c.Endpoint, "/")
	if endpoint == "" {
		endpoint = "aws"
		if strings.HasPrefix(c.Region, "cn-") {
			endpoint = "aws-cn"
		}
		if strings.HasPrefix(c.Region, "us-gov-") {
			endpoint = "aws-us-gov"
		}
	} else if u, err := url.Parse(endpoint); err == nil {
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		endpoint = u.String()
	}
	sum := sha256.Sum256([]byte(endpoint + "\x00" + bucket))
	return hex.EncodeToString(sum[:])
}

type DirectorySize struct {
	Bytes     sql.NullInt64
	CheckedAt sql.NullTime
}

func (s *Store) EnsureSize(ctx context.Context, bucket, prefix string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO size_buckets(id) VALUES($1) ON CONFLICT DO NOTHING`, bucket)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO directory_sizes(bucket_id,prefix) VALUES($1,$2) ON CONFLICT DO NOTHING`, bucket, prefix)
	return err
}

func (s *Store) Size(ctx context.Context, bucket, prefix string) (v DirectorySize, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT bytes,checked_at FROM directory_sizes WHERE bucket_id=$1 AND prefix=$2`, bucket, prefix).Scan(&v.Bytes, &v.CheckedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

// sizeLock uses one session for the entire mutation/publication. Mutations may
// proceed together. Publication tries an exclusive lock without waiting, so
// reconciliation never queues an exclusive lock ahead of incoming uploads.
func (s *Store) sizeLock(ctx context.Context, bucket string, shared bool) (*sql.Conn, func(), error) {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	lock, unlock := "pg_advisory_lock", "pg_advisory_unlock"
	if shared {
		lock += "_shared"
		unlock += "_shared"
	}
	if shared {
		_, err = conn.ExecContext(ctx, `SELECT `+lock+`(hashtextextended($1, 6180329))`, bucket)
	} else {
		var acquired bool
		err = conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 6180329))`, bucket).Scan(&acquired)
		if err == nil && !acquired {
			conn.Close()
			return nil, nil, nil
		}
	}
	if err != nil {
		conn.Raw(func(any) error { return driver.ErrBadConn })
		conn.Close()
		return nil, nil, err
	}
	return conn, func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(cleanup, `SELECT `+unlock+`(hashtextextended($1, 6180329))`, bucket); err != nil {
			conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		conn.Close()
	}, nil
}

// TrySizePublishLock returns a nil connection when a write is in flight.
func (s *Store) TrySizePublishLock(ctx context.Context, bucket string) (*sql.Conn, func(), error) {
	return s.sizeLock(ctx, bucket, false)
}

type SizeChange struct {
	Key   string
	Delta int64
}

// SizeWriteLock also serializes the same physical objects when independent
// saved connections or overlapping mappings reach them. Existing HTTP locks
// are scoped to a connection ID and cannot provide this accounting guarantee.
func (s *Store) SizeWriteLock(ctx context.Context, bucket string, keys []string) (*sql.Conn, func(), error) {
	conn, release, err := s.sizeLock(ctx, bucket, true)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]int64, 0, len(keys))
	for _, key := range keys {
		ids = append(ids, lockID("size-write/"+bucket+"/"+key))
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids {
		if _, err = conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, id); err != nil {
			conn.Raw(func(any) error { return driver.ErrBadConn })
			release()
			return nil, nil, err
		}
	}
	return conn, func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for i := len(ids) - 1; i >= 0; i-- {
			if _, err := conn.ExecContext(cleanup, `SELECT pg_advisory_unlock($1)`, ids[i]); err != nil {
				conn.Raw(func(any) error { return driver.ErrBadConn })
				break
			}
		}
		release()
	}, nil
}

// FinishSizeWrite also runs after failed operations: a copy can succeed before
// a delete fails, and cancelled uploads can have reached S3. Unknown outcomes
// invalidate totals instead of displaying invented numbers.
func FinishSizeWrite(ctx context.Context, conn *sql.Conn, bucket string, changes []SizeChange, known bool) error {
	return FinishQuotaWrite(ctx, conn, bucket, changes, known, "")
}

func FinishQuotaWrite(ctx context.Context, conn *sql.Conn, bucket string, changes []SizeChange, known bool, operation string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = quotaGate(ctx, tx, bucket); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE size_buckets SET generation=generation+1 WHERE id=$1`, bucket); err != nil {
		return err
	}
	if !known {
		_, err = tx.ExecContext(ctx, `UPDATE directory_sizes SET bytes=NULL,checked_at=NULL WHERE bucket_id=$1`, bucket)
	} else {
		for _, change := range changes {
			_, err = tx.ExecContext(ctx, `UPDATE directory_sizes SET bytes=greatest(0,bytes+$3) WHERE bucket_id=$1 AND bytes IS NOT NULL AND (prefix='' OR left($2,length(prefix)+1)=prefix||'/')`, bucket, change.Key, change.Delta)
			if err != nil {
				return err
			}
		}
	}
	if err != nil {
		return err
	}
	if known && operation != "" {
		if _, err = tx.ExecContext(ctx, `DELETE FROM quota_reservations WHERE operation_id=$1`, operation); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SizeTargets is internal discovery only. Workers must resolve current scoped
// settings/credentials; job payloads never contain secrets or physical paths.
func (s *Store) SizeTargets(ctx context.Context, cursor string) ([]Directory, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+directoryColumns+` FROM directories WHERE id::text>$1 ORDER BY id::text LIMIT 200`, cursor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Directory
	for rows.Next() {
		d, err := scanDirectory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) attachSizes(ctx context.Context, dirs []Directory) error {
	// Reuse owner-scoped connection resolution. Do not expose a namespace-wide
	// query or allow a caller to ask for arbitrary bucket/prefix measurements.
	connections := map[string]Connection{}
	for i := range dirs {
		d := &dirs[i]
		c, ok := connections[d.ConnectionID]
		if !ok {
			var err error
			c, err = s.Connection(ctx, d.Owner, d.ConnectionID)
			if err != nil {
				return err
			}
			connections[d.ConnectionID] = c
		}
		v, err := s.Size(ctx, SizeBucket(c, d.Bucket), c.StoragePrefix(d.Owner, d.Prefix))
		if err != nil {
			return err
		}
		d.SizeBytes, d.SizeKnown = v.Bytes.Int64, v.Bytes.Valid
	}
	return nil
}
