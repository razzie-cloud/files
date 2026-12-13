package usage_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/razzie-cloud/files/internal/db"
	"github.com/razzie-cloud/files/internal/secrets"
	"github.com/razzie-cloud/files/internal/storage"
	rclonestorage "github.com/razzie-cloud/files/internal/storage/rclone"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/internal/testutil"
	"github.com/razzie-cloud/files/internal/usage"
)

const owner = "aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa"
const peer = "bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb"

type scanner struct {
	base  storage.SizeScanner
	calls atomic.Int32
	after func() error
}

func (s *scanner) StorageBytes(ctx context.Context, c store.Connection, d store.Directory, v secrets.Value) (int64, error) {
	s.calls.Add(1)
	n, err := s.base.StorageBytes(ctx, c, d, v)
	if err == nil && s.after != nil {
		err = s.after()
	}
	return n, err
}

type fixture struct {
	repo              *store.Store
	secrets           *secrets.Store
	c                 store.Connection
	d, peer           store.Directory
	raw, measured     storage.FS
	factory           *rclonestorage.Factory
	scan              *scanner
	engine            *usage.Engine
	credentials, keys secrets.Value
}

func setup(t *testing.T, encrypted bool) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{repo: &store.Store{DB: testutil.Database(t)}}
	f.secrets = secrets.New(f.repo.DB)
	remote, _ := testutil.S3(t, "size-test")
	u, _ := url.Parse(remote.URL)
	policy, err := rclonestorage.NewPolicy(u.Host, true)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := rclonestorage.StartEgress(policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	f.credentials = secrets.Value{AccessKey: "dummy", SecretKey: "dummy-secret"}
	f.keys = secrets.Value{Password: "size test encryption"}
	ref, err := f.secrets.Put(ctx, owner, f.credentials)
	if err != nil {
		t.Fatal(err)
	}
	f.c = store.Connection{Owner: owner, Name: "Shared", Shared: true, Bucket: "size-test", Provider: "Other", Endpoint: remote.URL, Region: "us-east-1", PathStyle: true, AccessMode: "writable", SecretRef: ref}
	if err = f.repo.SaveConnection(store.WithAdmin(ctx, true), &f.c); err != nil {
		t.Fatal(err)
	}
	f.d = store.Directory{Owner: owner, ConnectionID: f.c.ID, Name: "Files", Bucket: "size-test", Prefix: "root", EncryptionMode: "none", FilenameEncryption: "standard", FilenameEncoding: "base32", DirectoryEncryption: true, Suffix: ".bin"}
	if encrypted {
		f.d.EncryptionMode = "rclone_crypt"
		f.d.CryptSecretRef, err = f.secrets.Put(ctx, owner, f.keys)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = f.repo.SaveDirectory(ctx, &f.d); err != nil {
		t.Fatal(err)
	}
	f.peer = f.d
	f.peer.ID, f.peer.Owner = "", peer
	if encrypted {
		f.peer.CryptSecretRef, err = f.secrets.Put(ctx, peer, f.keys)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = f.repo.SaveDirectory(ctx, &f.peer); err != nil {
		t.Fatal(err)
	}
	f.factory = &rclonestorage.Factory{ProxyURL: proxy.URL, Policy: policy, MaxEntries: 1000}
	f.raw, err = f.factory.Open(ctx, f.c, f.d, f.credentials, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.raw.Close)
	f.factory.Meter = &usage.Meter{Repo: f.repo}
	f.measured, err = f.factory.Open(ctx, f.c, f.d, f.credentials, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.measured.Close)
	f.factory.MaxEntries = 1 // Only the scan handle has this interactive limit.
	f.scan = &scanner{base: f.factory}
	f.engine = &usage.Engine{Repo: f.repo, Secrets: f.secrets, Scanner: f.scan}
	return f
}

func (f *fixture) reconcile(d store.Directory) error {
	return f.engine.Reconcile(context.Background(), usage.ScanArgs{Owner: d.Owner, Directory: d.ID})
}
func (f *fixture) age(t *testing.T) {
	t.Helper()
	if _, err := f.repo.DB.Exec(`UPDATE directory_sizes SET checked_at=clock_timestamp()-interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) total(t *testing.T, d store.Directory, c store.Connection) store.DirectorySize {
	t.Helper()
	v, err := f.repo.Size(context.Background(), store.SizeBucket(c, d.Bucket), c.StoragePrefix(d.Owner, d.Prefix))
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func (f *fixture) assertActual(t *testing.T) int64 {
	t.Helper()
	actual, err := f.factory.StorageBytes(context.Background(), f.c, f.d, f.credentials)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []store.Directory{f.d, f.peer} {
		v := f.total(t, d, f.c)
		if !v.Bytes.Valid || v.Bytes.Int64 != actual {
			t.Fatalf("total %+v, actual %d", v, actual)
		}
	}
	dirs, err := f.repo.Directories(context.Background(), owner)
	if err != nil || len(dirs) == 0 || !dirs[0].SizeKnown || dirs[0].SizeBytes != actual {
		t.Fatalf("owner-scoped cards: %+v, %v", dirs, err)
	}
	return actual
}

func TestReconciliationDeduplicatesAndTracksPlainAndCrypt(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprint(encrypted), func(t *testing.T) {
			f := setup(t, encrypted)
			ctx := context.Background()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(f.raw.Put(ctx, "one", strings.NewReader("123")))
			must(f.raw.Put(ctx, "nested/two", strings.NewReader("12345")))
			// Concurrent replicas/mappings produce one recursive listing, even when
			// the interactive browser's entry limit would reject this directory.
			var wg sync.WaitGroup
			errs := make(chan error, 2)
			for _, d := range []store.Directory{f.d, f.peer} {
				wg.Add(1)
				go func() { defer wg.Done(); errs <- f.reconcile(d) }()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				must(err)
			}
			if f.scan.calls.Load() != 1 {
				t.Fatalf("duplicate listings: %d", f.scan.calls.Load())
			}
			initial := f.assertActual(t)
			if encrypted && initial <= 8 {
				t.Fatal("crypt overhead was not counted")
			}
			if !encrypted && initial != 8 {
				t.Fatalf("plain size: %d", initial)
			}
			checked := f.total(t, f.d, f.c).CheckedAt
			must(f.measured.Put(ctx, "one", strings.NewReader("replacement")))
			f.assertActual(t)
			must(f.measured.Put(ctx, "new", strings.NewReader("new file")))
			f.assertActual(t)
			must(f.measured.Remove(ctx, "nested/two", false))
			f.assertActual(t)
			must(f.measured.Move(ctx, "new", "renamed"))
			f.assertActual(t)
			must(f.measured.Mkdir(ctx, "empty"))
			must(f.measured.Remove(ctx, "empty", true))
			if f.total(t, f.d, f.c).CheckedAt != checked {
				t.Fatal("writes postpone full reconciliation")
			}
			// External writes and damaged derived totals are repaired once due.
			must(f.raw.Put(ctx, "external", strings.NewReader("external data")))
			_, err := f.repo.DB.Exec(`UPDATE directory_sizes SET bytes=123456`)
			must(err)
			f.age(t)
			must(f.reconcile(f.peer))
			f.assertActual(t)
			if f.scan.calls.Load() != 2 {
				t.Fatal("24-hour rescan missing")
			}
		})
	}
}

func TestScanRejectsConcurrentWriteAndRetainsLastGoodTotal(t *testing.T) {
	f := setup(t, false)
	ctx := context.Background()
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	f.age(t)
	f.scan.after = func() error { return f.measured.Put(ctx, "during-scan", strings.NewReader("race")) }
	if err := f.reconcile(f.d); !errors.Is(err, usage.ErrChanged) {
		t.Fatalf("overlap: %v", err)
	}
	f.assertActual(t)
	if time.Since(f.total(t, f.d, f.c).CheckedAt.Time) < 24*time.Hour {
		t.Fatal("raced scan was published")
	}
	f.scan.after = func() error { return errors.New("failed listing page") }
	if err := f.reconcile(f.d); err == nil {
		t.Fatal("incomplete scan succeeded")
	}
	f.assertActual(t)
	f.scan.after = nil
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	f.assertActual(t)
}

type sizedFS interface {
	storage.FS
	storage.PhysicalSizer
}
type incompleteMove struct{ sizedFS }

func (f incompleteMove) Move(ctx context.Context, src, dst string) error {
	in, err := f.Open(ctx, src, 0, -1)
	if err != nil {
		return err
	}
	defer in.Close()
	if err = f.Put(ctx, dst, in); err != nil {
		return err
	}
	return storage.ErrMoveIncomplete
}

func TestPartialMoveAndOverlappingMappings(t *testing.T) {
	f := setup(t, false)
	ctx := context.Background()
	if err := f.raw.Put(ctx, "original", strings.NewReader("1234")); err != nil {
		t.Fatal(err)
	}
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	// An independent saved connection can expose a nested physical prefix.
	c := f.c
	c.ID = ""
	c.Name = "Alias"
	if err := f.repo.SaveConnection(store.WithAdmin(ctx, true), &c); err != nil {
		t.Fatal(err)
	}
	d := f.d
	d.ID = ""
	d.Name = "Nested"
	d.ConnectionID = c.ID
	d.Prefix = "root/nested"
	if err := f.repo.SaveDirectory(ctx, &d); err != nil {
		t.Fatal(err)
	}
	if err := f.reconcile(d); err != nil {
		t.Fatal(err)
	}
	fs := (&usage.Meter{Repo: f.repo}).Wrap(f.c, f.d, incompleteMove{f.raw.(sizedFS)})
	if err := fs.Move(ctx, "original", "nested/copied"); !errors.Is(err, storage.ErrMoveIncomplete) {
		t.Fatalf("partial move: %v", err)
	}
	if n := f.assertActual(t); n != 8 {
		t.Fatalf("both copies not counted: %d", n)
	}
	if v := f.total(t, d, c); !v.Bytes.Valid || v.Bytes.Int64 != 4 {
		t.Fatalf("nested total: %+v", v)
	}
	if err := f.measured.Remove(ctx, "nested/copied", false); err != nil {
		t.Fatal(err)
	}
	if v := f.total(t, d, c); v.Bytes.Int64 != 0 {
		t.Fatalf("nested delete: %+v", v)
	}
}

func TestRiverReplicasScheduleAndRecover(t *testing.T) {
	f := setup(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var schema string
	if err := f.repo.DB.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = db.MigrateQueue(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		e, err := usage.New(pool, f.repo, f.secrets, f.scan)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.Client.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() {
			stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := e.Client.StopAndCancel(stop); err != nil {
				t.Error(err)
			}
		}()
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f.total(t, f.d, f.c).Bytes.Valid {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := f.total(t, f.d, f.c); !v.Bytes.Valid {
		t.Fatal("River did not calculate initial size")
	}
	if f.scan.calls.Load() != 1 {
		t.Fatalf("replicas scanned twice: %d", f.scan.calls.Load())
	}
	// Reinserted jobs (e.g. retries/restarts) must skip a fresh physical scope.
	if err := f.reconcile(f.peer); err != nil {
		t.Fatal(err)
	}
	if f.scan.calls.Load() != 1 {
		t.Fatal("fresh scope scanned again")
	}
}

func TestConcurrentWritesThroughIndependentConnections(t *testing.T) {
	f := setup(t, false)
	ctx := context.Background()
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	c := f.c
	c.ID = ""
	c.Name = "Another connection"
	if err := f.repo.SaveConnection(store.WithAdmin(ctx, true), &c); err != nil {
		t.Fatal(err)
	}
	d := f.d
	d.ID = ""
	d.ConnectionID = c.ID
	d.Name = "Same physical root"
	if err := f.repo.SaveDirectory(ctx, &d); err != nil {
		t.Fatal(err)
	}
	other, err := f.factory.Open(ctx, c, d, f.credentials, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fs := f.measured
			if i%2 == 1 {
				fs = other
			}
			errs <- fs.Put(ctx, "same-key", strings.NewReader(strings.Repeat("x", i+1)))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	f.assertActual(t)
}

type unknownSize struct{ sizedFS }

func (unknownSize) PhysicalSize(context.Context, string) (int64, error) {
	return 0, errors.New("HEAD unavailable")
}

func TestUnknownOutcomeInvalidatesAndReconciles(t *testing.T) {
	f := setup(t, true)
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	fs := (&usage.Meter{Repo: f.repo}).Wrap(f.c, f.d, unknownSize{f.raw.(sizedFS)})
	if err := fs.Put(context.Background(), "uploaded", strings.NewReader("acknowledged")); err != nil {
		t.Fatal("accounting failure hid an S3 success:", err)
	}
	if v := f.total(t, f.d, f.c); v.Bytes.Valid || v.CheckedAt.Valid {
		t.Fatalf("uncertain total retained: %+v", v)
	}
	if err := f.reconcile(f.peer); err != nil {
		t.Fatal(err)
	}
	f.assertActual(t)
}

func TestUserPrefixedLocationsStaySeparate(t *testing.T) {
	f := setup(t, false)
	ctx := context.Background()
	c := f.c
	c.ID = ""
	c.Name = "User prefixes"
	c.UserIDPrefix = true
	if err := f.repo.SaveConnection(store.WithAdmin(ctx, true), &c); err != nil {
		t.Fatal(err)
	}
	var dirs []store.Directory
	for _, who := range []string{owner, peer} {
		d := f.d
		d.ID = ""
		d.Name = "Separate"
		d.Owner = who
		d.ConnectionID = c.ID
		if err := f.repo.SaveDirectory(ctx, &d); err != nil {
			t.Fatal(err)
		}
		if err := f.reconcile(d); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, d)
	}
	fs, err := f.factory.Open(ctx, c, dirs[0], f.credentials, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	if err = fs.Put(ctx, "private", strings.NewReader("123")); err != nil {
		t.Fatal(err)
	}
	if v := f.total(t, dirs[0], c); !v.Bytes.Valid || v.Bytes.Int64 != 3 {
		t.Fatalf("owner total: %+v", v)
	}
	if v := f.total(t, dirs[1], c); !v.Bytes.Valid || v.Bytes.Int64 != 0 {
		t.Fatalf("peer total: %+v", v)
	}
	if f.scan.calls.Load() != 2 {
		t.Fatal("distinct effective prefixes deduplicated")
	}
}

type slowPut struct {
	sizedFS
	started, proceed chan struct{}
}

func (s slowPut) Put(ctx context.Context, key string, in io.Reader) error {
	close(s.started)
	select {
	case <-s.proceed:
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.sizedFS.Put(ctx, key, in)
}

func TestScanDoesNotWaitForActiveUploads(t *testing.T) {
	f := setup(t, false)
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	f.age(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started, proceed := make(chan struct{}), make(chan struct{})
	fs := (&usage.Meter{Repo: f.repo}).Wrap(f.c, f.d, slowPut{f.raw.(sizedFS), started, proceed})
	done := make(chan error, 1)
	go func() { done <- fs.Put(ctx, "active", strings.NewReader("upload")) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := f.engine.Reconcile(ctx, usage.ScanArgs{Owner: f.d.Owner, Directory: f.d.ID})
	close(proceed)
	if writeErr := <-done; writeErr != nil {
		t.Fatal(writeErr)
	}
	if !errors.Is(err, usage.ErrChanged) {
		t.Fatalf("scan waited for upload: %v", err)
	}
	f.assertActual(t)
}

func TestAccountingUsesFixedBucket(t *testing.T) {
	f := setup(t, false)
	if err := f.reconcile(f.d); err != nil {
		t.Fatal(err)
	}
	c, d := f.c, f.d
	c.Bucket, d.Bucket = "size-test", ""
	fs, err := f.factory.Open(context.Background(), c, d, f.credentials, f.keys)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	if err = fs.Put(context.Background(), "fixed", strings.NewReader("123")); err != nil {
		t.Fatal(err)
	}
	if n := f.assertActual(t); n != 3 {
		t.Fatalf("fixed bucket total: %d", n)
	}
}
