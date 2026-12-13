package app

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/razzie-cloud/files/internal/config"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/tests/browser"
)

func TestSharedConnectionDetailsBrowser(t *testing.T) {
	if os.Getenv("CHROMIUM_EXECUTABLE_PATH") == "" {
		t.Skip("set CHROMIUM_EXECUTABLE_PATH for browser acceptance")
	}
	s, err := New(config.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, d := sharedDetailsFixture()
	personal := store.Connection{ID: "bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb", Name: "Personal files", Provider: "AWS", Bucket: "personal-bucket", AccessMode: "writable"}
	common := c
	common.ID = "cccccccc-cccc-4ccc-bccc-cccccccccccc"
	common.Name = "Common files"
	common.UserIDPrefix = false
	b := browser.Start(func(request browser.Request) browser.Response {
		u, _ := url.Parse(request.URL)
		if strings.HasPrefix(u.Path, "/static/") {
			return browser.Static(u.Path)
		}
		directory := d
		v := view{Page: "connections", Connections: []store.Connection{c, personal, common}}
		switch {
		case u.Path == "/":
			v.Page = "home"
			v.Directories = []store.Directory{d}
		case u.Path == "/directories/new":
			v.Page = "directory-form"
			directory.ID = ""
			directory.Prefix = ""
			if u.Query().Get("connection") == c.ID {
				v.Connection = &c
			} else {
				directory.ConnectionID = ""
				directory.Bucket = ""
			}
			v.Directory = &directory
		case strings.HasSuffix(u.Path, "/edit"):
			v.Page = "directory-form"
			v.Directory = &directory
		case strings.HasPrefix(u.Path, "/directories/"):
			v.Page = "browse"
			v.Directory = &directory
			v.Connection = &c
			v.Writable = true
		}
		r := httptest.NewRequest(request.Method, request.URL, strings.NewReader(request.PostData))
		for k, value := range request.Headers {
			r.Header.Set(k, value)
		}
		w := httptest.NewRecorder()
		s.render(w, withLanguage(r), v)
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
			for _, width := range []int{390, 768, 1440} {
				b.Viewport(width, 1000)
				b.Navigate("https://files.test/connections")
				b.Run(`
const card=el('.connection-card');
for(const secret of ['private-bucket','private-region','private-endpoint.example'])assert(!document.documentElement.outerHTML.includes(secret),'shared detail disclosed: '+secret);
assert(!card.querySelector('[name=bucket]'),'test form exposes bucket');
assert(!card.textContent.includes('Backblaze B2'),'shared provider disclosed');
assert(card.textContent.includes(document.documentElement.lang==='hu'?'rendszergazda':'administrator'),'managed hint missing');
assert(card.textContent.includes('100'),'quota missing');
assert(el('html').scrollWidth<=innerWidth+1,'connection list overflow');
const cards=[...document.querySelectorAll('.connection-card')];
if(innerWidth>1020){const first=cards[0].querySelector('.connection-actions a').getBoundingClientRect(),second=cards[1].querySelector('.connection-actions a').getBoundingClientRect();assert(Math.abs(first.top-second.top)<1&&Math.abs(first.height-second.height)<1,'card action alignment');}
const heading=card.querySelector('h2').getBoundingClientRect(),icon=card.querySelector('.folder-tile').getBoundingClientRect();
assert(Math.abs(heading.top+heading.height/2-icon.top-icon.height/2)<1,'connection name/icon centers');
`)
				captureQuotaScreenshot(t, b, fmt.Sprintf("shared-connections-%s-%s-%d.png", lang, theme, width))
				b.Run(`el('.connection-card .connection-actions a').click();await wait(()=>!!document.querySelector('[data-effective-path]'));await wait(()=>!document.querySelector('.htmx-settling'));
const bucket=el('[name=bucket]'),prefix=el('[name=prefix]'),select=el('[name=connection_id]');
assert(el('[data-directory-bucket]').hidden&&bucket.disabled&&!bucket.required,'shared bucket input available');
assert(!new FormData(bucket.form).has('bucket'),'shared form submits bucket');
assert(!document.documentElement.outerHTML.includes('private-bucket'),'shared bucket in HTML');
assert(!el('[data-effective-path]').hasAttribute('data-owner'),'physical user prefix in browser data');
prefix.value='reports';prefix.dispatchEvent(new Event('input',{bubbles:true}));
assert(el('[data-effective-path]').textContent.includes('reports/'),'relative preview missing');
assert(!el('[data-effective-path]').textContent.includes('s3://'),'shared physical path preview');
assert(el('[data-effective-path]').textContent.includes(document.documentElement.lang==='hu'?'Könyvtár elérési útja':'Directory path'),'preview language');
select.value='bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb';select.dispatchEvent(new Event('change',{bubbles:true}));
assert(!el('[data-directory-bucket]').hidden&&!bucket.disabled&&bucket.required,'personal bucket unavailable');
assert(bucket.value==='personal-bucket'&&bucket.readOnly,'personal fixed bucket changed');
assert(el('[data-effective-path]').textContent.includes('s3://personal-bucket/reports/'),'personal path missing');
select.value='cccccccc-cccc-4ccc-bccc-cccccccccccc';select.dispatchEvent(new Event('change',{bubbles:true}));
assert(bucket.disabled&&el('[data-directory-bucket]').hidden,'common bucket available');
assert(el('[data-effective-path]').textContent.includes(document.documentElement.lang==='hu'?'Az ezt a helyet':'Other users'),'common location warning missing');
select.value='aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa';select.dispatchEvent(new Event('change',{bubbles:true}));
assert(!el('[data-effective-path]').textContent.includes('undefined'),'invalid shared preview');
assert(!el('[data-effective-path]').textContent.includes('Other users'),'isolated location warning');
assert(prefix.value==='reports','selection lost prefix');
assert(el('html').scrollWidth<=innerWidth+1,'directory form overflow');
const name=el('[name=name]').getBoundingClientRect(),p=prefix.getBoundingClientRect(),connection=select.getBoundingClientRect();
assert(Math.abs(name.left-p.left)<1&&Math.abs(name.left-connection.left)<1,'directory control left edges');
assert(Math.abs(name.right-p.right)<1&&Math.abs(name.right-connection.right)<1,'directory control right edges');
assert(Math.abs(name.height-p.height)<1&&Math.abs(name.height-connection.height)<1,'directory control heights');
`)
				captureQuotaScreenshot(t, b, fmt.Sprintf("shared-directory-form-%s-%s-%d.png", lang, theme, width))
				for _, path := range []string{"/", "/directories/" + d.ID, "/directories/" + d.ID + "/edit"} {
					b.Navigate("https://files.test" + path)
					b.Run(`assert(!document.documentElement.outerHTML.includes('private-bucket'),'directory bucket disclosed');assert(document.body.textContent.includes('projects'),'relative prefix missing');assert(el('html').scrollWidth<=innerWidth+1,'directory view overflow');`)
					captureQuotaScreenshot(t, b, fmt.Sprintf("shared-directory-%s-%s-%s-%d.png", strings.ReplaceAll(path, "/", "_"), lang, theme, width))
				}
				// The generic Add directory form also reacts correctly when no connection was preselected.
				b.Navigate("https://files.test/directories/new")
				b.Run(`const select=el('[name=connection_id]');select.value='aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa';select.dispatchEvent(new Event('change',{bubbles:true}));assert(el('[name=bucket]').disabled&&el('[data-directory-bucket]').hidden,'generic shared selection requires bucket');`)
			}
		}
	}
	b.AssertNoErrors()
}
