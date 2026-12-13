package usage_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/razzie-cloud/files/internal/storage"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/internal/usage"
)

func limit(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
func (f *fixture) quotaScan(t *testing.T) {
	t.Helper()
	targets, err := f.repo.QuotaTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range targets {
		if err = f.engine.ReconcileQuota(context.Background(), usage.QuotaScanArgs{Scope: v.ID}); err != nil {
			t.Fatal(err)
		}
	}
}
func (f *fixture) quotas(t *testing.T, total, user int64) {
	t.Helper()
	if total > 0 {
		f.c.TotalQuota = limit(total)
	} else {
		f.c.TotalQuota = sql.NullInt64{}
	}
	if user > 0 {
		f.c.UserQuota = limit(user)
	} else {
		f.c.UserQuota = sql.NullInt64{}
	}
	if err := f.repo.SaveConnection(store.WithAdmin(context.Background(), true), &f.c); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) openQuota(t *testing.T, c store.Connection, d store.Directory) storage.FS {
	t.Helper()
	fs, err := f.factory.Open(context.Background(), c, d, f.credentials, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fs.Close)
	return fs
}
func requireContents(t *testing.T, fs storage.FS, key, want string) {
	t.Helper()
	obj, err := fs.Open(context.Background(), key, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()
	got, err := io.ReadAll(obj)
	if err != nil || string(got) != want {
		t.Fatalf("content %q, want %q; %v", got, want, err)
	}
}

func TestQuotaBaselineReplacementAndRetainedObjects(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprint(encrypted), func(t *testing.T) {
			ctx := context.Background()
			f := setup(t, encrypted)
			// Existing data is included when enabling limits, even when directory totals
			// were already measured. Crypt overhead is charged using actual object bytes.
			if err := f.measured.Put(ctx, "one", strings.NewReader("123456")); err != nil {
				t.Fatal(err)
			}
			physical, err := f.raw.(storage.PhysicalSizer).PhysicalSize(ctx, "one")
			if err != nil {
				t.Fatal(err)
			}
			f.quotas(t, physical, 0)
			fs := f.openQuota(t, f.c, f.d)
			if err = fs.Put(ctx, "another", strings.NewReader("x")); !errors.Is(err, store.ErrQuotaPending) {
				t.Fatal("missing baseline accepted", err)
			}
			f.quotaScan(t)
			if err = fs.Put(ctx, "one", strings.NewReader("654321")); err != nil {
				t.Fatal("same-size replacement", err)
			}
			if err = fs.Put(ctx, "one", strings.NewReader("1234567")); !errors.Is(err, store.ErrQuota) {
				t.Fatal("growing replacement", err)
			}
			requireContents(t, fs, "one", "654321")
			f.quotaScan(t)
			if err = fs.Put(ctx, "one", strings.NewReader("12")); err != nil {
				t.Fatal("shrinking replacement", err)
			}
			// Lowering a quota below existing usage keeps reads, shrink and delete usable.
			f.quotas(t, 1, 0)
			if err = fs.Put(ctx, "two", strings.NewReader("2")); !errors.Is(err, store.ErrQuota) {
				t.Fatal("over-limit growth", err)
			}
			f.quotaScan(t)
			if err = fs.Remove(ctx, "one", false); err != nil {
				t.Fatal("delete over quota", err)
			}
			// Reconciliation has no dependency on an attached mapping.
			if err = f.raw.Put(ctx, "retained", strings.NewReader("retained")); err != nil {
				t.Fatal(err)
			}
			for _, d := range []store.Directory{f.d, f.peer} {
				if err = f.repo.RemoveDirectory(ctx, d.Owner, d.ID, d.Revision); err != nil {
					t.Fatal(err)
				}
			}
			f.age(t)
			f.quotaScan(t)
			v, err := f.repo.Size(ctx, store.SizeBucket(f.c, f.c.Bucket), "")
			if err != nil || !v.Bytes.Valid || v.Bytes.Int64 <= 1 {
				t.Fatal("detached data lost", v, err)
			}
		})
	}
}

func TestUserAndPoolQuotasAcrossConnections(t *testing.T) {
	ctx := context.Background()
	f := setup(t, false)
	c := f.c
	c.ID = ""
	c.Name = "Private prefixes"
	c.UserIDPrefix = true
	c.TotalQuota = limit(10)
	c.UserQuota = limit(6)
	if err := f.repo.SaveConnection(store.WithAdmin(ctx, true), &c); err != nil {
		t.Fatal(err)
	}
	d := f.d
	d.ID = ""
	d.ConnectionID = c.ID
	d.Name = "Quota files"
	if err := f.repo.SaveDirectory(ctx, &d); err != nil {
		t.Fatal(err)
	}
	other := d
	other.ID = ""
	other.Owner = peer
	if err := f.repo.SaveDirectory(ctx, &other); err != nil {
		t.Fatal(err)
	}
	firstFS := f.openQuota(t, c, d)
	peerFS := f.openQuota(t, c, other)
	f.quotaScan(t)
	if err := firstFS.Put(ctx, "one", strings.NewReader("123456")); err != nil {
		t.Fatal(err)
	}
	if err := peerFS.Put(ctx, "two", strings.NewReader("1234")); err != nil {
		t.Fatal(err)
	}
	if err := firstFS.Put(ctx, "one", strings.NewReader("1234567")); !errors.Is(err, store.ErrUserQuota) && !errors.Is(err, store.ErrQuota) {
		t.Fatal(err)
	}
	f.quotaScan(t)
	if err := peerFS.Put(ctx, "two", strings.NewReader("12345")); !errors.Is(err, store.ErrQuota) {
		t.Fatal("shared pool exceeded", err)
	}
	f.quotaScan(t)
	if err := firstFS.Remove(ctx, "one", false); err != nil {
		t.Fatal(err)
	}
	if err := peerFS.Put(ctx, "two", strings.NewReader("12345")); err != nil {
		t.Fatal(err)
	}
	// A personal connection reaching the same physical UUID root cannot bypass
	// the shared connection's per-user cap.
	alias := c
	alias.ID = ""
	alias.Name = "Personal alias"
	alias.Shared = false
	alias.UserIDPrefix = false
	alias.TotalQuota = sql.NullInt64{}
	alias.UserQuota = sql.NullInt64{}
	if err := f.repo.SaveConnection(ctx, &alias); err != nil {
		t.Fatal(err)
	}
	aliasDir := d
	aliasDir.ID = ""
	aliasDir.ConnectionID = alias.ID
	aliasDir.Name = "Alias files"
	aliasDir.Prefix = peer + "/" + d.Prefix
	if err := f.repo.SaveDirectory(ctx, &aliasDir); err != nil {
		t.Fatal(err)
	}
	aliasFS := f.openQuota(t, alias, aliasDir)
	if err := aliasFS.Put(ctx, "bypass", strings.NewReader("12")); !errors.Is(err, store.ErrUserQuota) {
		t.Fatal("alias bypass", err)
	}
	c.TotalQuota = sql.NullInt64{}
	if err := f.repo.SaveConnection(store.WithAdmin(ctx, true), &c); err != nil {
		t.Fatal(err)
	}
	f.quotaScan(t)
	if err := firstFS.Put(ctx, "one", strings.NewReader("123456")); err != nil {
		t.Fatal("user-only quota", err)
	}
	if err := peerFS.Put(ctx, "two", strings.NewReader("123456")); err != nil {
		t.Fatal("unexpected common limit", err)
	}
	if err := peerFS.Put(ctx, "two", strings.NewReader("1234567")); !errors.Is(err, store.ErrUserQuota) {
		t.Fatal("user-only limit ignored", err)
	}
}

type simultaneousReader struct {
	entered *sync.WaitGroup
	release <-chan struct{}
	done    bool
}

func (r *simultaneousReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	r.entered.Done()
	<-r.release
	return copy(p, "123456"), nil
}
func TestQuotaConcurrentReplicasReserveSamePool(t *testing.T) {
	ctx := context.Background()
	f := setup(t, false)
	f.quotas(t, 10, 0)
	f.quotaScan(t)
	var entered sync.WaitGroup
	entered.Add(2)
	release := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		fs := f.openQuota(t, f.c, f.d)
		go func() {
			results <- fs.Put(ctx, fmt.Sprintf("upload-%d", i), &simultaneousReader{entered: &entered, release: release})
		}()
	}
	entered.Wait()
	close(release)
	succeeded := 0
	for range 2 {
		err := <-results
		if err == nil {
			succeeded++
		} else if !errors.Is(err, store.ErrQuota) && !errors.Is(err, store.ErrQuotaPending) {
			t.Fatal(err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful uploads: %d", succeeded)
	}
	f.quotaScan(t)
	v, err := f.repo.Size(ctx, store.SizeBucket(f.c, f.c.Bucket), "")
	if err != nil || v.Bytes.Int64 != 6 {
		t.Fatal(v, err)
	}
}

func TestQuotaCrashReservationRecovery(t *testing.T) {
	ctx := context.Background()
	f := setup(t, false)
	f.quotas(t, 10, 0)
	f.quotaScan(t)
	bucket := store.SizeBucket(f.c, f.c.Bucket)
	conn, release, err := f.repo.SizeWriteLock(ctx, bucket, []string{f.raw.PhysicalKey("crashed")})
	if err != nil {
		t.Fatal(err)
	}
	w, err := store.BeginQuotaWrite(ctx, conn, bucket, []string{f.raw.PhysicalKey("crashed")})
	if err != nil {
		release()
		t.Fatal(err)
	}
	if err = w.Reserve(ctx, []store.SizeChange{{Key: f.raw.PhysicalKey("crashed"), Delta: 6}}); err != nil {
		release()
		t.Fatal(err)
	}
	if err = f.raw.Put(ctx, "crashed", strings.NewReader("123456")); err != nil {
		release()
		t.Fatal(err)
	}
	if _, err = f.repo.DB.Exec(`UPDATE quota_reservations SET created_at=clock_timestamp()-interval '2 minutes'`); err != nil {
		release()
		t.Fatal(err)
	}
	targets, err := f.repo.QuotaTargets(ctx)
	if err != nil {
		release()
		t.Fatal(err)
	}
	if err = f.engine.ReconcileQuota(ctx, usage.QuotaScanArgs{Scope: targets[0].ID}); !errors.Is(err, usage.ErrChanged) {
		release()
		t.Fatal("scan published during active write", err)
	}
	release() // Simulate process death before FinishQuotaWrite.
	fs := f.openQuota(t, f.c, f.d)
	if err = fs.Put(ctx, "other", strings.NewReader("12345")); !errors.Is(err, store.ErrQuota) {
		t.Fatal("lost crash reservation", err)
	}
	f.quotaScan(t)
	var count int
	if err = f.repo.DB.QueryRow(`SELECT count(*) FROM quota_reservations`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = fs.Put(ctx, "fits", strings.NewReader("1234")); err != nil {
		t.Fatal("recovered capacity", err)
	}
}

func TestQuotaMoveReservesPossibleDuplicate(t *testing.T) {
	ctx := context.Background()
	f := setup(t, false)
	f.quotas(t, 10, 0)
	f.quotaScan(t)
	fs := f.openQuota(t, f.c, f.d)
	if err := fs.Put(ctx, "source", strings.NewReader("123456")); err != nil {
		t.Fatal(err)
	}
	if err := fs.Move(ctx, "source", "destination"); !errors.Is(err, store.ErrQuota) {
		t.Fatal("unreserved copy", err)
	}
	requireContents(t, fs, "source", "123456")
	f.quotaScan(t)
	f.quotas(t, 12, 0)
	if err := fs.Move(ctx, "source", "destination"); err != nil {
		t.Fatal(err)
	}
	requireContents(t, fs, "destination", "123456")
}

func TestQuotaPartialMoveAccountsForBothCopies(t *testing.T) {
	ctx := context.Background()
	f := setup(t, false)
	f.quotas(t, 12, 0)
	f.quotaScan(t)
	fs := f.openQuota(t, f.c, f.d)
	if err := fs.Put(ctx, "source", strings.NewReader("123456")); err != nil {
		t.Fatal(err)
	}
	partial := (&usage.Meter{Repo: f.repo}).Wrap(f.c, f.d, incompleteMove{f.raw.(sizedFS)})
	if err := partial.Move(ctx, "source", "copy"); !errors.Is(err, storage.ErrMoveIncomplete) {
		t.Fatal(err)
	}
	f.quotaScan(t)
	v, err := f.repo.Size(ctx, store.SizeBucket(f.c, f.c.Bucket), "")
	if err != nil || v.Bytes.Int64 != 12 {
		t.Fatal("duplicate unaccounted", v, err)
	}
	if err = fs.Put(ctx, "other", strings.NewReader("x")); !errors.Is(err, store.ErrQuota) {
		t.Fatal("quota ignored duplicate", err)
	}
}
