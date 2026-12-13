package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

var ErrForbidden = errors.New("administrator required for shared connections")

var ErrNotFound = errors.New("not found")
var ErrConflict = errors.New("configuration changed, name already exists, or backing prefixes overlap")

type Connection struct {
	ID, Owner, Name, Provider, Endpoint, Region, AccessMode, SecretRef, Bucket string
	PathStyle, Shared, UserIDPrefix, InUse                                     bool
	Revision                                                                   int64
	TotalQuota, UserQuota                                                      sql.NullInt64
	TotalUsage, UserUsage                                                      DirectorySize
}
type Directory struct {
	ID, Owner, ConnectionID, Name, Bucket, Prefix, EncryptionMode string
	FilenameEncryption, FilenameEncoding, Suffix, CryptSecretRef  string
	ReadOnly, DirectoryEncryption                                 bool
	Revision, ConnectionRevision                                  int64
	SizeBytes                                                     int64
	SizeKnown                                                     bool
}

func (d Directory) Writable(c Connection) bool { return c.AccessMode == "writable" && !d.ReadOnly }

type Repository interface {
	Ping(context.Context) error
	// Shares lists owner-scoped links; an empty directory selects all directories.
	Shares(context.Context, string, string) ([]Share, error)
	PublicShare(context.Context, string) (Share, error)
	CreateShare(context.Context, *Share) error
	RemoveShare(context.Context, string, string, string) error
	Connections(context.Context, string) ([]Connection, error)
	Connection(context.Context, string, string) (Connection, error)
	SaveConnection(context.Context, *Connection) error
	RemoveConnection(context.Context, string, string, int64) error
	Directories(context.Context, string) ([]Directory, error)
	Directory(context.Context, string, string) (Directory, error)
	SaveDirectory(context.Context, *Directory) error
	RemoveDirectory(context.Context, string, string, int64) error
	Lock(context.Context, string) (func(), error)
	LockMany(context.Context, []string) (func(), error)
}
type Store struct{ DB *sql.DB }

func (s *Store) Ping(ctx context.Context) error { return s.DB.PingContext(ctx) }
func translate(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23503" || pg.Code == "23514") {
		return ErrConflict
	}
	return err
}

const connectionColumns = "id,owner_user_id,name,provider,endpoint,region,path_style,access_mode,secret_ref,revision,shared,user_id_prefix,EXISTS(SELECT 1 FROM directories WHERE connection_id=storage_connections.id),bucket,total_quota_bytes,user_quota_bytes"
const directoryColumns = "id,owner_user_id,connection_id,name,bucket,prefix,read_only,encryption_mode,filename_encryption,directory_encryption,filename_encoding,suffix,COALESCE(crypt_secret_ref,''),revision"

type scanner interface{ Scan(...any) error }

func scanConnection(row scanner) (c Connection, err error) {
	err = row.Scan(&c.ID, &c.Owner, &c.Name, &c.Provider, &c.Endpoint, &c.Region, &c.PathStyle, &c.AccessMode, &c.SecretRef, &c.Revision, &c.Shared, &c.UserIDPrefix, &c.InUse, &c.Bucket, &c.TotalQuota, &c.UserQuota)
	return c, translate(err)
}
func scanDirectory(row scanner) (d Directory, err error) {
	err = row.Scan(&d.ID, &d.Owner, &d.ConnectionID, &d.Name, &d.Bucket, &d.Prefix, &d.ReadOnly, &d.EncryptionMode, &d.FilenameEncryption, &d.DirectoryEncryption, &d.FilenameEncoding, &d.Suffix, &d.CryptSecretRef, &d.Revision)
	return d, translate(err)
}
func (s *Store) Connections(ctx context.Context, owner string) ([]Connection, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT "+connectionColumns+" FROM storage_connections WHERE (owner_user_id=$1 OR shared) ORDER BY shared DESC,name", owner)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Connection{}
	for rows.Next() {
		c, e := scanConnection(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	for i := range out {
		if e = s.attachQuotaUsage(ctx, owner, &out[i]); e != nil {
			return nil, e
		}
	}
	return out, nil
}
func (s *Store) Connection(ctx context.Context, owner, id string) (Connection, error) {
	if _, e := uuid.Parse(id); e != nil {
		return Connection{}, ErrNotFound
	}
	c, err := scanConnection(s.DB.QueryRowContext(ctx, "SELECT "+connectionColumns+" FROM storage_connections WHERE id=$1 AND (owner_user_id=$2 OR shared)", id, owner))
	if err == nil {
		err = s.attachQuotaUsage(ctx, owner, &c)
	}
	return c, err
}
func (s *Store) SaveConnection(ctx context.Context, c *Connection) error {
	if c.Shared && !IsAdmin(ctx) {
		return ErrForbidden
	}
	if c.UserIDPrefix && !c.Shared {
		return ErrConflict
	}
	var previous Connection
	if c.ID != "" {
		old, err := s.Connection(ctx, c.Owner, c.ID)
		if err != nil {
			return err
		}
		previous = old
		if old.Shared && !IsAdmin(ctx) {
			return ErrForbidden
		}
		if old.Shared != c.Shared || old.Owner != c.Owner {
			return ErrConflict
		}
	}
	if err := c.ValidateQuotas(); err != nil {
		return err
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	newBaseline := c.TotalQuota.Valid && !previous.TotalQuota.Valid || c.UserQuota.Valid && !previous.UserQuota.Valid
	finish := func() error {
		if (c.TotalQuota.Valid || c.UserQuota.Valid) && (newBaseline || c.Endpoint != previous.Endpoint || c.Region != previous.Region || c.Bucket != previous.Bucket || c.UserIDPrefix != previous.UserIDPrefix) {
			bucket := SizeBucket(*c, c.Bucket)
			if _, err := tx.ExecContext(ctx, `UPDATE size_buckets SET generation=generation+1 WHERE id=$1`, bucket); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE directory_sizes SET bytes=NULL,checked_at=NULL WHERE bucket_id=$1`, bucket); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	if c.ID == "" {
		c.ID = uuid.NewString()
		_, e := tx.ExecContext(ctx, `INSERT INTO storage_connections(id,owner_user_id,name,provider,endpoint,region,path_style,access_mode,secret_ref,shared,user_id_prefix,bucket,total_quota_bytes,user_quota_bytes) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, c.ID, c.Owner, c.Name, c.Provider, c.Endpoint, c.Region, c.PathStyle, c.AccessMode, c.SecretRef, c.Shared, c.UserIDPrefix, c.Bucket, c.TotalQuota, c.UserQuota)
		if e != nil {
			return translate(e)
		}
		if e = finish(); e != nil {
			return e
		}
		c.Revision = 1
		return nil
	}
	res, e := tx.ExecContext(ctx, `UPDATE storage_connections SET name=$3,provider=$4,endpoint=$5,region=$6,path_style=$7,access_mode=$8,secret_ref=$9,user_id_prefix=$11,bucket=$12,total_quota_bytes=$13,user_quota_bytes=$14,revision=revision+1,updated_at=now() WHERE id=$1 AND owner_user_id=$2 AND revision=$10`, c.ID, c.Owner, c.Name, c.Provider, c.Endpoint, c.Region, c.PathStyle, c.AccessMode, c.SecretRef, c.Revision, c.UserIDPrefix, c.Bucket, c.TotalQuota, c.UserQuota)
	if e != nil {
		return translate(e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return ErrConflict
	}
	if e = finish(); e != nil {
		return e
	}
	c.Revision++
	return nil
}
func remove(ctx context.Context, db *sql.DB, table, owner, id string, revision int64) error {
	if _, e := uuid.Parse(id); e != nil {
		return ErrNotFound
	}
	res, e := db.ExecContext(ctx, "DELETE FROM "+table+" WHERE id=$1 AND owner_user_id=$2 AND revision=$3", id, owner, revision)
	if e != nil {
		return translate(e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}
func (s *Store) RemoveConnection(ctx context.Context, owner, id string, revision int64) error {
	c, err := s.Connection(ctx, owner, id)
	if err != nil {
		return err
	}
	if c.Shared && !IsAdmin(ctx) {
		return ErrForbidden
	}
	return remove(ctx, s.DB, "storage_connections", c.Owner, id, revision)
}
func (s *Store) RemoveDirectory(ctx context.Context, owner, id string, revision int64) error {
	return remove(ctx, s.DB, "directories", owner, id, revision)
}
func (s *Store) Directories(ctx context.Context, owner string) ([]Directory, error) {
	rows, e := s.DB.QueryContext(ctx, "SELECT "+directoryColumns+" FROM directories WHERE owner_user_id=$1 ORDER BY name", owner)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Directory{}
	for rows.Next() {
		d, e := scanDirectory(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	return out, s.attachSizes(ctx, out)
}
func (s *Store) Directory(ctx context.Context, owner, id string) (Directory, error) {
	if _, e := uuid.Parse(id); e != nil {
		return Directory{}, ErrNotFound
	}
	return scanDirectory(s.DB.QueryRowContext(ctx, "SELECT "+directoryColumns+" FROM directories WHERE id=$1 AND owner_user_id=$2", id, owner))
}
func (s *Store) SaveDirectory(ctx context.Context, d *Directory) error {
	// A saved directory's physical location and crypt options are immutable.
	// Renaming the view and making it read-only never rewrite stored objects.
	if d.ID != "" {
		res, e := s.DB.ExecContext(ctx, `UPDATE directories SET name=$3,read_only=$4,revision=revision+1,updated_at=now() WHERE id=$1 AND owner_user_id=$2 AND revision=$5`, d.ID, d.Owner, d.Name, d.ReadOnly, d.Revision)
		if e != nil {
			return translate(e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return ErrConflict
		}
		d.Revision++
		return nil
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	c, e := scanConnection(tx.QueryRowContext(ctx, "SELECT "+connectionColumns+" FROM storage_connections WHERE id=$1 AND (owner_user_id=$2 OR shared) FOR SHARE", d.ConnectionID, d.Owner))
	if e != nil {
		return e
	}
	if d.ConnectionRevision != 0 && d.ConnectionRevision != c.Revision {
		return ErrConflict
	}
	d.Bucket, e = c.BucketFor(d.Bucket)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", lockID(d.ConnectionID+"/"+d.Bucket)); e != nil {
		return e
	}
	rows, e := tx.QueryContext(ctx, "SELECT prefix FROM directories WHERE connection_id=$1 AND bucket=$2 AND owner_user_id=$3", d.ConnectionID, d.Bucket, d.Owner)
	if e != nil {
		return e
	}
	overlap := false
	for rows.Next() {
		var prefix string
		if e = rows.Scan(&prefix); e != nil {
			rows.Close()
			return e
		}
		if prefix == d.Prefix || prefix == "" || d.Prefix == "" || strings.HasPrefix(prefix, d.Prefix+"/") || strings.HasPrefix(d.Prefix, prefix+"/") {
			overlap = true
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	if overlap {
		return ErrConflict
	}
	d.ID = uuid.NewString()
	_, e = tx.ExecContext(ctx, `INSERT INTO directories(id,owner_user_id,connection_id,name,bucket,prefix,read_only,encryption_mode,filename_encryption,directory_encryption,filename_encoding,suffix,crypt_secret_ref) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,NULLIF($13,''))`, d.ID, d.Owner, d.ConnectionID, d.Name, d.Bucket, d.Prefix, d.ReadOnly, d.EncryptionMode, d.FilenameEncryption, d.DirectoryEncryption, d.FilenameEncoding, d.Suffix, d.CryptSecretRef)
	if e != nil {
		return translate(e)
	}
	d.Revision = 1
	return tx.Commit()
}
func lockID(key string) int64 { h := fnv.New64a(); h.Write([]byte(key)); return int64(h.Sum64()) }
func (s *Store) Lock(ctx context.Context, key string) (func(), error) {
	return s.LockMany(ctx, []string{key})
}

// Hold all object locks on one session, ordered by advisory-lock ID. Acquiring
// separate pooled connections for each key can exhaust the pool under load.
func (s *Store) LockMany(ctx context.Context, keys []string) (func(), error) {
	ids := make([]int64, 0, len(keys))
	for _, key := range keys {
		ids = append(ids, lockID(key))
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	conn, e := s.DB.Conn(ctx)
	if e != nil {
		return nil, e
	}
	for _, id := range ids {
		if _, e = conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", id); e != nil {
			// Cancellation can race with acquisition. Discard the session to
			// release this lock and every lock already acquired by this call.
			conn.Raw(func(any) error { return driver.ErrBadConn })
			conn.Close()
			return nil, e
		}
	}
	return func() { // Unlock even if the request context has been canceled.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for i := len(ids) - 1; i >= 0; i-- {
			if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", ids[i]); err != nil {
				conn.Raw(func(any) error { return driver.ErrBadConn })
				break
			}
		}
		conn.Close()
	}, nil
}

func (s *Store) attachQuotaUsage(ctx context.Context, owner string, c *Connection) (err error) {
	if c.TotalQuota.Valid {
		c.TotalUsage, err = s.Size(ctx, SizeBucket(*c, c.Bucket), "")
		if err != nil {
			return err
		}
	}
	if c.UserQuota.Valid {
		c.UserUsage, err = s.Size(ctx, SizeBucket(*c, c.Bucket), owner)
	}
	return err
}
