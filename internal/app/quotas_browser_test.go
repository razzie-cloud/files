package app

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/razzie-cloud/files/internal/config"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/tests/browser"
)

func TestConnectionQuotasBrowser(t *testing.T) {
	if os.Getenv("CHROMIUM_EXECUTABLE_PATH") == "" {
		t.Skip("set CHROMIUM_EXECUTABLE_PATH for browser acceptance")
	}
	s, err := New(config.Config{MaxUploadBytes: 1 << 30}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := store.Connection{ID: testOwner, Owner: testOwner, Name: "Shared files", Provider: "AWS", Bucket: "shared-files", Shared: true, UserIDPrefix: true, AccessMode: "writable", TotalQuota: sqlLimit(100 << 30), UserQuota: sqlLimit(20 << 30), TotalUsage: store.DirectorySize{Bytes: sqlLimit(40 << 30)}, UserUsage: store.DirectorySize{Bytes: sqlLimit(15 << 30)}}
	b := browser.Start(func(request browser.Request) browser.Response {
		u, _ := url.Parse(request.URL)

		if strings.HasPrefix(u.Path, "/static/") {
			return browser.Static(u.Path)
		}
		r := httptest.NewRequest(request.Method, request.URL, strings.NewReader(request.PostData))
		for key, value := range request.Headers {
			r.Header.Set(key, value)
		}
		r = r.WithContext(store.WithAdmin(r.Context(), true))
		w := httptest.NewRecorder()
		if request.Method == "POST" {
			s.fail(w, withLanguage(r), invalidInput("Enter a positive storage limit in GiB, or leave it blank."), 422)
		} else {
			form := c
			v := view{Page: "connections", Admin: true, Connection: &form, Connections: []store.Connection{c}}
			if u.Path == "/connections/new" {
				form = store.Connection{Provider: "AWS", AccessMode: "writable"}
				v.ConnectionForm = true
			}
			if strings.Contains(u.Path, "/edit") {
				v.ConnectionForm = true
			}
			if strings.HasPrefix(u.Path, "/directories/") {
				v = view{Page: "browse", Connection: &c, Directory: &store.Directory{ID: testOwner, Owner: testOwner, Name: "Documents", Bucket: c.Bucket, EncryptionMode: "none"}, Writable: true}
			}
			s.render(w, withLanguage(r), v)
		}
		headers := map[string]string{}
		for k := range w.Header() {
			headers[k] = w.Header().Get(k)
		}
		return browser.Response{Type: "text/html", Status: w.Code, Body: w.Body.Bytes(), Headers: headers}
	})
	defer b.Close()
	b.Call("Network.enable", nil)
	for _, lang := range []string{"en", "hu"} {
		b.Call("Network.setExtraHTTPHeaders", map[string]any{"headers": map[string]string{"Accept-Language": lang}})
		for _, theme := range []string{"light", "dark"} {
			b.Call("Emulation.setEmulatedMedia", map[string]any{"features": []any{map[string]string{"name": "prefers-color-scheme", "value": theme}}})
			for _, width := range []int{320, 390, 768, 1440} {
				b.Viewport(width, 1000)
				b.Navigate("https://files.test/connections")
				captureQuotaScreenshot(t, b, fmt.Sprintf("quota-list-%s-%s-%d.png", lang, theme, width))
				b.Run(`assert(el('html').scrollWidth<=innerWidth+1,'connection card overflow');
assert(el('.connection-card').textContent.match(/40[.,]0 GiB/),'total usage');
assert(el('.connection-card').textContent.match(/15[.,]0 GiB/),'personal usage');
el('.connection-actions a').click();
await wait(()=>el('#connection-dialog').open);
await wait(()=>!document.querySelector('.htmx-settling'));
assert(el('#connection-dialog [name=bucket]').required,'shared bucket optional');
assert(el('[name=total_quota_gib]').value==='100','saved total');
assert(el('[name=user_quota_gib]').value==='20','saved user limit');
assert(!el('[data-quota-options]').hidden,'quota fields hidden');
assert(el('#connection-dialog article').scrollWidth<=el('#connection-dialog article').clientWidth+1,'dialog overflow');
const total=el('[name=total_quota_gib]').getBoundingClientRect(),user=el('[name=user_quota_gib]').getBoundingClientRect();
assert(Math.abs(total.height-user.height)<1,'quota input heights');
if(innerWidth>760){assert(Math.abs(total.bottom-user.bottom)<1,'quota inputs misaligned');
const labels=[...document.querySelectorAll('[data-quota-options] label')].map(e=>e.getBoundingClientRect());
assert(Math.abs(labels[0].top-labels[1].top)<1,'quota labels misaligned');}
el('[name=total_quota_gib]').value='-1';
assert(!el('[name=total_quota_gib]').checkValidity(),'negative quota accepted');
assert(el('[name=total_quota_gib]').validationMessage.includes(document.documentElement.lang==='hu'?'pozitív':'positive'),'quota browser validation language');
el('[name=total_quota_gib]').value='0';
el('[name=total_quota_gib]').dispatchEvent(new Event('input',{bubbles:true}));
el('[data-connection-form]').requestSubmit();
await wait(()=>el('#connection-feedback').textContent.trim().length>0);
assert(el('#connection-dialog').open,'error closed dialog');
assert(el('[name=total_quota_gib]').value==='0','draft lost');
assert(el('[name=user_quota_gib]').value==='20','other quota draft lost');
`)
				b.Run(`el('[name=total_quota_gib]').value='100';el('[data-quota-options]').scrollIntoView({block:'center'});`)
				captureQuotaScreenshot(t, b, fmt.Sprintf("quotas-%s-%s-%d.png", lang, theme, width))
				b.Run(`el('[data-close-connection]').click();await wait(()=>!el('#connection-dialog').open);
el('#add-connection').click();await wait(()=>el('#connection-dialog').open);
await wait(()=>!document.querySelector('.htmx-settling'));
assert(!el('#connection-dialog [name=bucket]').required,'personal bucket required');
assert(el('[data-quota-options]').hidden,'personal quota options visible');
el('[name=shared]').click();
assert(el('#connection-dialog [name=bucket]').required,'new shared bucket optional');
assert(!el('#connection-dialog [name=bucket]').checkValidity(),'empty shared bucket accepted');
assert(el('#connection-dialog [name=bucket]').validationMessage.includes(document.documentElement.lang==='hu'?'tárolót':'bucket'),'bucket browser validation language');
assert(!el('[data-quota-options]').hidden,'new shared quotas unavailable');
assert(el('[name=user_quota_gib]').disabled,'common connection offers user quota');
el('[name=user_id_prefix][type=checkbox]').click();
assert(!el('[name=user_quota_gib]').disabled,'prefixed user quota disabled');
el('[name=user_quota_gib]').value='12';
el('[name=user_id_prefix][type=checkbox]').click();
assert(el('[name=user_quota_gib]').disabled,'hidden user quota submitted');
el('[name=user_id_prefix][type=checkbox]').click();
assert(el('[name=user_quota_gib]').value==='12','prefix switch lost draft');
assert(el('html').scrollWidth<=innerWidth+1,'new form overflow');`)
				b.Navigate("https://files.test/directories/" + testOwner)
				b.Run(`assert(el('html').scrollWidth<=innerWidth+1,'quota browse overflow');
                assert(el('.browse-tools').textContent.match(/40[.,]0 GiB/),'browse total usage');
                assert(el('.browse-tools').textContent.match(/15[.,]0 GiB/),'browse personal usage');`)
				captureQuotaScreenshot(t, b, fmt.Sprintf("quota-browse-%s-%s-%d.png", lang, theme, width))
			}
		}
	}
	b.AssertNoErrors()
}

func sqlLimit(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }

func captureQuotaScreenshot(t *testing.T, b *browser.Browser, name string) {
	t.Helper()
	dir := os.Getenv("FILES_BROWSER_SCREENSHOTS")
	if dir == "" {
		return
	}
	var shot struct{ Data string }
	if err := json.Unmarshal(b.Call("Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true}), &shot); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
		t.Fatal(err)
	}
}
