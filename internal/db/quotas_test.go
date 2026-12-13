package db_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"github.com/razzie-cloud/files/internal/db"
	"github.com/razzie-cloud/files/internal/secrets"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/internal/testutil"
)

func TestQuotaUpgradeRetainsUnrestrictedSharedConnections(t *testing.T) {
	ctx := context.Background()
	database := testutil.EmptyDatabase(t)
	provider, err := goose.NewProvider(goose.DialectPostgres, database, os.DirFS("migrations"), goose.WithLogger(goose.NopLogger()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = provider.UpTo(ctx, 6); err != nil {
		t.Fatal(err)
	}
	owner, member, id := uuid.NewString(), uuid.NewString(), uuid.NewString()
	ref, err := secrets.New(database).Put(ctx, owner, secrets.Value{AccessKey: "retained", SecretKey: "retained-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = database.Exec(`INSERT INTO storage_connections(id,owner_user_id,name,provider,region,access_mode,secret_ref,shared,user_id_prefix) VALUES($1,$2,'Legacy','AWS','us-east-1','writable',$3,true,true)`, id, owner, ref); err != nil {
		t.Fatal(err)
	}
	dirs := []string{uuid.NewString(), uuid.NewString()}
	for i, bucket := range []string{"first-bucket", "second-bucket"} {
		if _, err = database.Exec(`INSERT INTO directories(id,owner_user_id,connection_id,name,bucket,prefix,read_only,encryption_mode) VALUES($1,$2,$3,$4,$4,'data',false,'none')`, dirs[i], member, id, bucket); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Migrate(ctx, database); err != nil {
		t.Fatal("upgrade failed", err)
	}
	if err = db.Migrate(ctx, database); err != nil {
		t.Fatal("repeat upgrade", err)
	}
	repo := &store.Store{DB: database}
	c, err := repo.Connection(ctx, member, id)
	if err != nil || c.Bucket != "" {
		t.Fatal("legacy connection changed", c, err)
	}
	if _, err = c.BucketFor("first-bucket"); !errors.Is(err, store.ErrSharedBucket) {
		t.Fatal("unrestricted shared connection usable", err)
	}
	c.Bucket = "first-bucket"
	if err = repo.SaveConnection(store.WithAdmin(ctx, true), &c); !errors.Is(err, store.ErrConflict) {
		t.Fatal("incompatible legacy mappings accepted", err)
	}
	second, err := repo.Directory(ctx, member, dirs[1])
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.RemoveDirectory(ctx, member, second.ID, second.Revision); err != nil {
		t.Fatal(err)
	}
	if err = repo.SaveConnection(store.WithAdmin(ctx, true), &c); err != nil {
		t.Fatal("compatible legacy migration", err)
	}
	first, err := repo.Directory(ctx, member, dirs[0])
	if err != nil || first.Prefix != "data" || first.Bucket != "first-bucket" {
		t.Fatal("mapping rewritten", first, err)
	}
	credentials, err := secrets.New(database).Get(ctx, owner, c.SecretRef)
	if err != nil || credentials.SecretKey != "retained-secret" {
		t.Fatal("credentials changed", err)
	}
}
