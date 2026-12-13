package app

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/razzie-cloud/files/internal/config"
	"github.com/razzie-cloud/files/internal/identity"
	"github.com/razzie-cloud/files/internal/store"
)

func sharedDetailsFixture() (store.Connection, store.Directory) {
	c := store.Connection{ID: testOwner, Owner: testOwner, Name: "Team files", Provider: "Backblaze", Endpoint: "https://private-endpoint.example", Region: "private-region", Bucket: "private-bucket", Shared: true, UserIDPrefix: true, AccessMode: "writable", SecretRef: "private-secret-ref", TotalQuota: sqlLimit(100 << 30), UserQuota: sqlLimit(20 << 30)}
	d := store.Directory{ID: testOwner, Owner: testOwner, ConnectionID: c.ID, Name: "Documents", Bucket: c.Bucket, Prefix: "projects", EncryptionMode: "none"}
	return c, d
}

func TestSharedConnectionDetailsPresentation(t *testing.T) {
	s, err := New(config.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, shared := range []bool{false, true} {
		for _, admin := range []bool{false, true} {
			for _, lang := range []string{"en", "hu"} {
				for _, fragment := range []bool{false, true} {
					for _, page := range []string{"connections", "home", "directory-form", "browse"} {
						t.Run(fmt.Sprintf("%s/shared=%v/admin=%v/%s/fragment=%v", page, shared, admin, lang, fragment), func(t *testing.T) {
							c, d := sharedDetailsFixture()
							c.Shared = shared
							v := view{Page: page, Connections: []store.Connection{c}, Connection: &c, Directories: []store.Directory{d}, Directory: &d, Writable: true}
							if page == "directory-form" {
								d.ID = ""
							}
							r := httptest.NewRequest("GET", "/", nil)
							r.Header.Set("Accept-Language", lang)
							if fragment {
								r.Header.Set("HX-Request", "true")
							}
							r = r.WithContext(context.WithValue(store.WithAdmin(r.Context(), admin), userKey{}, identity.User{ID: testOwner}))
							w := httptest.NewRecorder()
							s.render(w, withLanguage(r), v)
							html := w.Body.String()
							hidden := shared && !admin
							for _, value := range []string{c.Bucket, c.Endpoint, c.Region} {
								want := !hidden && (value == c.Bucket || page == "connections")
								if strings.Contains(html, value) != want {
									t.Fatalf("%q visibility, hidden=%v: %s", value, hidden, html)
								}
							}
							if strings.Contains(html, c.SecretRef) {
								t.Fatal("credential reference disclosed")
							}
							if page == "connections" && strings.Contains(html, `class="muted">Backblaze B2</p>`) != !hidden {
								t.Fatal("provider visibility")
							}
							if page == "directory-form" {
								if hidden && (strings.Contains(html, `data-owner=`) || strings.Contains(html, `data-fixed-bucket=`) || strings.Contains(html, `name="bucket" value="private-bucket"`)) {
									t.Fatal("managed location in browser data")
								}
								if hidden && !strings.Contains(html, `data-managed="true"`) {
									t.Fatal("missing managed selection")
								}
							} else if page != "connections" && !strings.Contains(html, d.Prefix) {
								t.Fatal("relative prefix hidden")
							}
						})
					}
				}
			}
		}
	}
	// An existing mapping's settings must use its connection's visibility policy.
	c, d := sharedDetailsFixture()
	for _, admin := range []bool{false, true} {
		r := httptest.NewRequest("GET", "/", nil)
		r = r.WithContext(store.WithAdmin(r.Context(), admin))
		w := httptest.NewRecorder()
		s.render(w, r, view{Page: "directory-form", Directory: &d, Connections: []store.Connection{c}})
		if strings.Contains(w.Body.String(), c.Bucket) != admin || !strings.Contains(w.Body.String(), d.Prefix) {
			t.Fatal("existing mapping location visibility", w.Body.String())
		}
	}
}

func TestHomeSharedConnectionLocation(t *testing.T) {
	c, d := sharedDetailsFixture()
	repo := firstUseRepo{t: t, connections: []store.Connection{c}, directories: []store.Directory{d}}
	s, err := New(config.Config{}, repo, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Auth-Request-User", testOwner)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 || strings.Contains(w.Body.String(), c.Bucket) || !strings.Contains(w.Body.String(), d.Prefix) {
		t.Fatal("home exposed shared bucket", w.Code, w.Body.String())
	}
}
