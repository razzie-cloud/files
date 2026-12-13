package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrSharedBucket = errors.New("shared connections require a bucket")
var ErrQuota = errors.New("connection storage quota exceeded")
var ErrUserQuota = errors.New("user storage quota exceeded")
var ErrQuotaPending = errors.New("storage quota measurement pending")

func (c Connection) ValidateQuotas() error {
	if c.Shared && c.Bucket == "" {
		return ErrSharedBucket
	}
	if c.TotalQuota.Valid && (!c.Shared || c.TotalQuota.Int64 <= 0) {
		return ErrConflict
	}
	if c.UserQuota.Valid && (!c.Shared || !c.UserIDPrefix || c.UserQuota.Int64 <= 0) {
		return ErrConflict
	}
	return nil
}

type QuotaScope struct{ ID, Bucket, Prefix, ConnectionID string }
type quotaPolicy struct {
	Connection
	namespace string
}

type quotaQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Internal physical-scope discovery. Never exposed as an owner-visible lookup.
func quotaPolicies(ctx context.Context, q quotaQuerier, bucket string) ([]quotaPolicy, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+connectionColumns+" FROM storage_connections WHERE shared AND bucket<>'' AND (total_quota_bytes IS NOT NULL OR user_quota_bytes IS NOT NULL) ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []quotaPolicy
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		namespace := SizeBucket(c, c.Bucket)
		if bucket == "" || namespace == bucket {
			out = append(out, quotaPolicy{c, namespace})
		}
	}
	return out, rows.Err()
}
func quotaGate(ctx context.Context, q quotaQuerier, bucket string) error {
	_, err := q.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, lockID("quota/"+bucket))
	return err
}
func withinPrefix(key, prefix string) bool { return prefix == "" || strings.HasPrefix(key, prefix+"/") }

func ensureQuotaScope(ctx context.Context, q quotaQuerier, c quotaPolicy, prefix string) (QuotaScope, error) {
	v := QuotaScope{Bucket: c.namespace, Prefix: prefix, ConnectionID: c.ID}
	if _, err := q.ExecContext(ctx, `INSERT INTO size_buckets(id) VALUES($1) ON CONFLICT DO NOTHING`, v.Bucket); err != nil {
		return v, err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO directory_sizes(bucket_id,prefix) VALUES($1,$2) ON CONFLICT DO NOTHING`, v.Bucket, prefix); err != nil {
		return v, err
	}
	err := q.QueryRowContext(ctx, `INSERT INTO quota_scopes(id,bucket_id,prefix,connection_id) VALUES($1,$2,$3,$4) ON CONFLICT(bucket_id,prefix) DO NOTHING RETURNING id`, uuid.NewString(), v.Bucket, prefix, c.ID).Scan(&v.ID)
	if errors.Is(err, sql.ErrNoRows) {
		err = q.QueryRowContext(ctx, `UPDATE quota_scopes SET connection_id=COALESCE(connection_id,$3) WHERE bucket_id=$1 AND prefix=$2 RETURNING id`, v.Bucket, prefix, c.ID).Scan(&v.ID)
	} else if err == nil {
		_, err = q.ExecContext(ctx, `UPDATE directory_sizes SET bytes=NULL,checked_at=NULL WHERE bucket_id=$1 AND prefix=$2`, v.Bucket, prefix)
	}
	return v, err
}

type QuotaWrite struct {
	ID, Bucket string
	Scopes     []QuotaScope
	conn       *sql.Conn
}

// BeginQuotaWrite runs while the caller holds its physical bucket's shared
// mutation lock and object locks. Reservations survive process failure.
func BeginQuotaWrite(ctx context.Context, conn *sql.Conn, bucket string, keys []string) (*QuotaWrite, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = quotaGate(ctx, tx, bucket); err != nil {
		return nil, err
	}
	policies, err := quotaPolicies(ctx, tx, bucket)
	if err != nil {
		return nil, err
	}
	w := &QuotaWrite{ID: uuid.NewString(), Bucket: bucket, conn: conn}
	seen := map[string]bool{}
	for _, c := range policies {
		prefixes := map[string]bool{}
		if c.TotalQuota.Valid {
			prefixes[""] = true
		}
		if c.UserQuota.Valid {
			for _, key := range keys {
				root, _, found := strings.Cut(key, "/")
				if id, e := uuid.Parse(root); found && e == nil && id.String() == root {
					prefixes[root] = true
				}
			}
		}
		for prefix := range prefixes {
			if seen[prefix] {
				continue
			}
			seen[prefix] = true
			v, err := ensureQuotaScope(ctx, tx, c, prefix)
			if err != nil {
				return nil, err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO quota_reservations(operation_id,scope_id,bytes) VALUES($1,$2,0)`, w.ID, v.ID); err != nil {
				return nil, err
			}
			w.Scopes = append(w.Scopes, v)
		}
	}
	if len(w.Scopes) > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE size_buckets SET generation=generation+1 WHERE id=$1`, bucket); err != nil {
			return nil, err
		}
	}
	return w, tx.Commit()
}

// Reserve replaces this operation's reservation with its maximum positive
// growth. Both limits and other replicas' reservations are read under one short
// bucket transaction lock. No network upload holds a database transaction open.
func (w *QuotaWrite) Reserve(ctx context.Context, changes []SizeChange) error {
	if len(w.Scopes) == 0 {
		return nil
	}
	tx, err := w.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = quotaGate(ctx, tx, w.Bucket); err != nil {
		return err
	}
	policies, err := quotaPolicies(ctx, tx, w.Bucket)
	if err != nil {
		return err
	}
	for _, scope := range w.Scopes {
		var requested int64
		for _, change := range changes {
			if change.Delta > 0 && withinPrefix(change.Key, scope.Prefix) {
				if requested > math.MaxInt64-change.Delta {
					return ErrQuota
				}
				requested += change.Delta
			}
		}
		var limit sql.NullInt64
		for _, c := range policies {
			candidate := c.TotalQuota
			if scope.Prefix != "" {
				candidate = c.UserQuota
			}
			if candidate.Valid && (!limit.Valid || candidate.Int64 < limit.Int64) {
				limit = candidate
			}
		}
		if !limit.Valid || requested == 0 {
			continue
		}
		var used sql.NullInt64
		var others int64
		err = tx.QueryRowContext(ctx, `SELECT d.bytes,COALESCE((SELECT sum(r.bytes) FROM quota_reservations r WHERE r.scope_id=$1 AND r.operation_id<>$2),0) FROM directory_sizes d WHERE d.bucket_id=$3 AND d.prefix=$4`, scope.ID, w.ID, w.Bucket, scope.Prefix).Scan(&used, &others)
		if err != nil {
			return err
		}
		if !used.Valid {
			return ErrQuotaPending
		}
		if used.Int64 > limit.Int64 || others > limit.Int64-used.Int64 || requested > limit.Int64-used.Int64-others {
			if scope.Prefix != "" {
				return ErrUserQuota
			}
			return ErrQuota
		}
		if _, err = tx.ExecContext(ctx, `UPDATE quota_reservations SET bytes=greatest(bytes,$3) WHERE operation_id=$1 AND scope_id=$2`, w.ID, scope.ID, requested); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// QuotaTargets retains roots independently of attached directory mappings.
func (s *Store) QuotaTargets(ctx context.Context) ([]QuotaScope, error) {
	policies, err := quotaPolicies(ctx, s.DB, "")
	if err != nil {
		return nil, err
	}
	for _, c := range policies {
		if _, err = s.DB.ExecContext(ctx, `UPDATE quota_scopes SET connection_id=$2 WHERE bucket_id=$1 AND connection_id IS NULL`, c.namespace, c.ID); err != nil {
			return nil, err
		}
		prefixes := []string{}
		if c.TotalQuota.Valid {
			prefixes = append(prefixes, "")
		}
		if c.UserQuota.Valid {
			rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT owner_user_id::text FROM directories WHERE connection_id=$1`, c.ID)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var owner string
				if err = rows.Scan(&owner); err != nil {
					rows.Close()
					return nil, err
				}
				prefixes = append(prefixes, owner)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return nil, err
			}
		}
		for _, prefix := range prefixes {
			tx, e := s.DB.BeginTx(ctx, nil)
			if e != nil {
				return nil, e
			}
			if e = quotaGate(ctx, tx, c.namespace); e == nil {
				_, e = ensureQuotaScope(ctx, tx, c, prefix)
			}
			if e != nil {
				tx.Rollback()
				return nil, e
			}
			if e = tx.Commit(); e != nil {
				return nil, e
			}
		}
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id,bucket_id,prefix,connection_id FROM quota_scopes WHERE connection_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QuotaScope
	for rows.Next() {
		var v QuotaScope
		if err = rows.Scan(&v.ID, &v.Bucket, &v.Prefix, &v.ConnectionID); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) QuotaTarget(ctx context.Context, id string) (QuotaScope, Connection, error) {
	var v QuotaScope
	err := s.DB.QueryRowContext(ctx, `SELECT id,bucket_id,prefix,connection_id FROM quota_scopes WHERE id=$1 AND connection_id IS NOT NULL`, id).Scan(&v.ID, &v.Bucket, &v.Prefix, &v.ConnectionID)
	if err != nil {
		return v, Connection{}, translate(err)
	}
	c, err := scanConnection(s.DB.QueryRowContext(ctx, "SELECT "+connectionColumns+" FROM storage_connections WHERE id=$1", v.ConnectionID))
	if err == nil && SizeBucket(c, c.Bucket) != v.Bucket {
		policies, e := quotaPolicies(ctx, s.DB, v.Bucket)
		if e != nil {
			return v, c, e
		}
		if len(policies) == 0 {
			return v, c, ErrNotFound
		}
		c = policies[0].Connection
		_, err = s.DB.ExecContext(ctx, `UPDATE quota_scopes SET connection_id=$2 WHERE id=$1`, v.ID, c.ID)
	}
	return v, c, err
}

// PublishQuotaSize is called only with the exclusive bucket publication lock.
// A stable full scan repairs crashed/uncertain operations and their reservations.
func PublishQuotaSize(ctx context.Context, conn *sql.Conn, v QuotaScope, generation, bytes int64, c Connection) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int64
	if err = tx.QueryRowContext(ctx, `SELECT revision FROM storage_connections WHERE id=$1 FOR SHARE`, c.ID).Scan(&current); err != nil {
		return err
	}
	if current != c.Revision {
		return ErrConflict
	}
	if err = quotaGate(ctx, tx, v.Bucket); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE directory_sizes SET bytes=$3,checked_at=clock_timestamp() WHERE bucket_id=$1 AND prefix=$2 AND (SELECT generation FROM size_buckets WHERE id=$1)=$4`, v.Bucket, v.Prefix, bytes, generation)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM quota_reservations WHERE scope_id=$1`, v.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// Age only controls recovery scheduling, never permission to release capacity.
func (s *Store) QuotaNeedsScan(ctx context.Context, v QuotaScope) (bool, error) {
	size, err := s.Size(ctx, v.Bucket, v.Prefix)
	if err != nil {
		return false, err
	}
	if !size.Bytes.Valid || !size.CheckedAt.Valid || size.CheckedAt.Time.Add(24*time.Hour).Before(time.Now()) {
		return true, nil
	}
	var pending bool
	err = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM quota_reservations WHERE scope_id=$1 AND created_at<clock_timestamp()-interval '1 minute')`, v.ID).Scan(&pending)
	return pending, err
}
