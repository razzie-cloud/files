package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/razzie-cloud/files/internal/config"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/tests/browser"
	"golang.org/x/crypto/bcrypt"
)

func TestFilesLanguageNegotiation(t *testing.T) {
	s, err := New(config.Config{}, firstUseRepo{t: t}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	for _, tc := range []struct {
		header, tag, copy string
	}{
		{"", "en", "Add your first connection"},
		{"fr, en;q=0.8", "en", "Add your first connection"},
		{"en;q=0.5, hu-HU;q=0.9", "hu", "Add hozzá az első kapcsolatot"},
	} {
		for _, fragment := range []bool{false, true} {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("X-Auth-Request-User", testOwner)
			r.Header.Set("Accept-Language", tc.header)
			if fragment {
				r.Header.Set("HX-Request", "true")
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			assertFilesLanguage(t, w, http.StatusOK, tc.tag, tc.copy)
			if strings.Contains(w.Body.String(), `<html lang="`+tc.tag+`">`) == fragment {
				t.Fatal("response did not match the requested HTML representation")
			}
			if len(w.Result().Cookies()) != 0 || strings.Contains(w.Body.String(), "data-language-switch") {
				t.Fatal("unexpected language preference control in the response")
			}
		}
	}
}

func TestFilesLocalizedConnectionValidation(t *testing.T) {
	cfg := config.Config{Origin: "https://files.test"}
	s, err := New(cfg, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", cfg.Origin+"/connections", strings.NewReader("name=&provider=Other"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", cfg.Origin)
	r.Header.Set("X-Auth-Request-User", testOwner)
	r.Header.Set("Accept-Language", "hu")
	r.Header.Set("HX-Request", "true")
	r.Header.Set("HX-Target", "connection-feedback")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	assertFilesLanguage(t, w, http.StatusUnprocessableEntity, "hu", "Add meg a nevet, a szolgáltatót, a régiót és a hozzáférési módot.")
	if w.Header().Get("HX-Retarget") != "#connection-feedback" || strings.Contains(w.Body.String(), "<html") {
		t.Fatal("validation response should retain the connection dialog")
	}
}

func TestFilesLocalizedPublicSharePassword(t *testing.T) {
	cfg := config.Config{Origin: "https://files.test", ShareOrigin: "https://shared.test"}
	s, err := New(cfg, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 64)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	share := store.Share{ID: id, PasswordHash: string(hash), IsDirectory: true}
	s.shares.entries = map[string]shareCacheEntry{id: {value: shareSnapshot{Share: share}, until: time.Now().Add(time.Minute)}}
	handler := s.Handler()
	base := cfg.ShareOrigin + "/s/" + id
	r := httptest.NewRequest("GET", base, nil)
	r.Header.Set("Accept-Language", "hu-HU")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	assertFilesLanguage(t, w, http.StatusOK, "hu", "Ez a megosztás jelszóval védett")
	if strings.Contains(w.Body.String(), "Bejelentkezett fiók") {
		t.Fatal("guest page rendered the signed-in account control")
	}

	r = httptest.NewRequest("POST", base+"/unlock", strings.NewReader("password=incorrect"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", cfg.ShareOrigin)
	r.Header.Set("Accept-Language", "hu")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	assertFilesLanguage(t, w, http.StatusForbidden, "hu", "Hibás jelszó.")
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("failed password check set a session cookie")
	}
}

func TestFilesLocalizedDocumentPreview(t *testing.T) {
	s, err := New(config.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/download?inline=1", nil)
	r.Header.Set("Accept-Language", "hu")
	w := httptest.NewRecorder()
	s.serveDownload(w, withLanguage(r), &documentFS{size: maxDocumentBytes + 1}, "document.txt")
	assertFilesLanguage(t, w, http.StatusRequestEntityTooLarge, "hu", `<html lang="hu">`, "2 MiB-os korlátját")
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("localized document lost the sandbox")
	}
}

func TestFilesLanguageBrowser(t *testing.T) {
	if os.Getenv("CHROMIUM_EXECUTABLE_PATH") == "" && os.Getenv("PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH") == "" {
		t.Skip("set CHROMIUM_EXECUTABLE_PATH for browser testing")
	}
	cfg := config.Config{Origin: "https://files.test", ShareOrigin: "https://shared.test"}
	s, err := New(cfg, firstUseRepo{t: t}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	b := browser.Start(func(request browser.Request) browser.Response {
		r := httptest.NewRequest(request.Method, request.URL, strings.NewReader(request.PostData))
		for name, value := range request.Headers {
			r.Header.Set(name, value)
		}
		r.Header.Set("X-Auth-Request-User", testOwner)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		headers := map[string]string{}
		for name := range w.Header() {
			headers[name] = w.Header().Get(name)
		}
		return browser.Response{Status: w.Code, Body: w.Body.Bytes(), Type: headers["Content-Type"], Headers: headers}
	})
	defer b.Close()
	b.Call("Network.enable", nil)
	b.Call("Network.setExtraHTTPHeaders", map[string]any{"headers": map[string]string{"Accept-Language": "hu-HU"}})
	b.Navigate(cfg.Origin + "/")
	b.Run(`assert(document.documentElement.lang==='hu','Hungarian document language');
el('.sidebar a[href="/connections"]').click();
await wait(()=>el('#main').textContent.includes('Még nincsenek kapcsolatok'));
filesCast.stop();
assert(el('[data-cast-status]').textContent==='Az átküldés leállt.','Hungarian Cast status');`)
	b.AssertNoErrors()
}

func assertFilesLanguage(t *testing.T, w *httptest.ResponseRecorder, status int, tag string, copy ...string) {
	t.Helper()
	h := w.Result().Header
	if w.Code != status || h.Get("Content-Language") != tag || !strings.Contains(strings.Join(h.Values("Vary"), ","), "Accept-Language") {
		t.Fatalf("status %d and headers %v", w.Code, h)
	}
	for _, text := range copy {
		if !strings.Contains(w.Body.String(), text) {
			t.Fatalf("response missing %q", text)
		}
	}
}
