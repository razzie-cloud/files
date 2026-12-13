package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/razzie-cloud/files/internal/config"
	"github.com/razzie-cloud/files/internal/secrets"
	rclonestorage "github.com/razzie-cloud/files/internal/storage/rclone"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/internal/testutil"
)

func TestQuotaInputPreservesExactBytes(t *testing.T) {
	for _, n := range []int64{1, 32, 1 << 20, 1 << 30, (1 << 63) - 1} {
		got, err := parseQuota(quotaInput(sql.NullInt64{Int64: n, Valid: true}))
		if err != nil || !got.Valid || got.Int64 != n {
			t.Fatal(n, got, err)
		}
	}
	for _, text := range []string{"-1", "0", "NaN", "1/3", "0.00000000001", "99999999999999999999999"} {
		if got, err := parseQuota(text); err == nil {
			t.Fatal("accepted invalid quota", text, got)
		}
	}
	if v, err := parseQuota(""); err != nil || v.Valid {
		t.Fatal(v, err)
	}
}

func TestSharedConnectionQuotaWorkflow(t *testing.T) {
	ctx := context.Background()
	database := testutil.Database(t)
	repo := &store.Store{DB: database}
	const origin = "https://files.test"
	gateway, sign := sharedGateway(t, origin)
	policy, err := rclonestorage.NewPolicy("", false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(config.Config{Origin: origin, AccessGatewayURL: gateway}, repo, secrets.New(database), nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	request := func(path string, admin bool, values url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", origin+path, strings.NewReader(values.Encode()))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("HX-Request", "true")
		r.Header.Set("HX-Target", "connection-feedback")
		r.Header.Set("Accept-Language", "hu")
		sign(r, testOwner, admin)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	values := url.Values{"name": {"Quota connection"}, "provider": {"AWS"}, "access_mode": {"writable"}, "access_key": {"key"}, "secret_key": {"secret"}, "shared": {"on"}, "user_id_prefix": {"on"}, "total_quota_gib": {"100"}, "user_quota_gib": {"20"}}
	if out := request("/connections", false, values); out.Code != 403 {
		t.Fatal("member managed shared quotas", out.Code)
	}
	if out := request("/connections", true, values); out.Code != 422 || !strings.Contains(out.Body.String(), "tárolót") {
		t.Fatal("missing shared bucket", out.Code, out.Body.String())
	}
	values.Set("bucket", "bucket")
	if out := request("/connections", true, values); out.Code != 200 {
		t.Fatal("create", out.Code, out.Body.String())
	}
	connections, err := repo.Connections(ctx, testOwner)
	if err != nil || len(connections) != 1 {
		t.Fatal(connections, err)
	}
	c := connections[0]
	if c.TotalQuota.Int64 != 100<<30 || c.UserQuota.Int64 != 20<<30 {
		t.Fatal(c)
	}
	values.Set("revision", fmt.Sprint(c.Revision))
	values.Del("shared")
	target := "/connections/" + c.ID + "/update"
	values.Set("total_quota_gib", "0")
	if out := request(target, true, values); out.Code != 422 || out.Header().Get("HX-Retarget") != "#connection-feedback" {
		t.Fatal("invalid quota", out.Code, out.Body.String())
	}
	values.Set("total_quota_gib", "50")
	values.Del("user_id_prefix")
	if out := request(target, true, values); out.Code != 422 {
		t.Fatal("user quota without prefix", out.Code)
	}
	values.Set("user_quota_gib", "")
	if out := request(target, true, values); out.Code != 200 {
		t.Fatal("common quota", out.Code, out.Body.String())
	}
	c, err = repo.Connection(ctx, testOwner, c.ID)
	if err != nil || c.UserQuota.Valid || c.UserIDPrefix || c.TotalQuota.Int64 != 50<<30 {
		t.Fatal(c, err)
	}
	values.Set("revision", fmt.Sprint(c.Revision))
	values.Set("total_quota_gib", "")
	if out := request(target, true, values); out.Code != 200 {
		t.Fatal("unlimited", out.Code)
	}
	c, err = repo.Connection(ctx, testOwner, c.ID)
	if err != nil || c.TotalQuota.Valid {
		t.Fatal(c, err)
	}
	// The schema also enforces forged policy updates and mandatory shared buckets.
	for _, query := range []string{
		`UPDATE storage_connections SET bucket='' WHERE id=$1`,
		`UPDATE storage_connections SET user_quota_bytes=1 WHERE id=$1`,
		`UPDATE storage_connections SET total_quota_bytes=-1 WHERE id=$1`,
	} {
		if _, err = database.Exec(query, c.ID); err == nil {
			t.Fatal("SQL policy bypass", query)
		}
	}
}
