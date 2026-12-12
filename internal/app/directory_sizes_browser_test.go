package app

import (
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
	"github.com/razzie-cloud/files/internal/storage"
	"github.com/razzie-cloud/files/internal/store"
	"github.com/razzie-cloud/files/tests/browser"
)

func TestDirectorySizesBrowser(t *testing.T) {
	if os.Getenv("CHROMIUM_EXECUTABLE_PATH") == "" {
		t.Skip("set CHROMIUM_EXECUTABLE_PATH for browser acceptance")
	}
	s, err := New(config.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dirs := []store.Directory{
		{ID: testOwner, Name: "Documents", Bucket: "documents", Prefix: "personal", SizeKnown: true, SizeBytes: 14889779},
		{ID: "bbbbbbbb-bbbb-4bbb-bbbb-bbbbbbbbbbbb", Name: "Encrypted archive", Bucket: "archive", EncryptionMode: "rclone_crypt", ReadOnly: true},
		{ID: "cccccccc-cccc-4ccc-bccc-cccccccccccc", Name: "Empty", Bucket: "empty", SizeKnown: true},
	}
	b := browser.Start(func(request browser.Request) browser.Response {
		u, _ := url.Parse(request.URL)
		if strings.HasPrefix(u.Path, "/static/") {
			return browser.Static(u.Path)
		}
		v := view{Page: "home", Directories: dirs}
		if u.Path != "/" {
			v = view{Page: "browse", Directory: &dirs[0], Entries: []storage.Entry{{Name: "nested", Path: "nested", Directory: true}}}
		}
		r := httptest.NewRequest("GET", request.URL, nil)
		r.Header.Set("Accept-Language", u.Query().Get("lang"))
		w := httptest.NewRecorder()
		s.render(w, withLanguage(r), v)
		return browser.Response{Type: "text/html", Body: w.Body.Bytes(), Headers: map[string]string{"Content-Security-Policy": "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"}}
	})
	defer b.Close()
	for _, lang := range []string{"en", "hu"} {
		for _, theme := range []string{"light", "dark"} {
			b.Call("Emulation.setEmulatedMedia", map[string]any{"features": []any{map[string]string{"name": "prefers-color-scheme", "value": theme}}})
			for _, width := range []int{320, 390, 768, 1440} {
				b.Viewport(width, 1000)
				b.Navigate("https://files.test/?lang=" + lang)
				b.Run(`
const cards=[...document.querySelectorAll('.directory-card')];
assert(cards.length===3,'missing directory cards');
assert(el('html').scrollWidth<=innerWidth+1,'page overflow');
const totals=cards.map(c=>c.querySelector('.directory-size'));
assert(totals.every(Boolean),'card total missing');
assert(totals[0].textContent.includes('MiB'),'known size missing');
assert(totals[2].textContent.includes('0 B'),'empty confused with unknown');
assert(!totals[1].textContent.includes('0 B'),'unknown displayed as zero');
assert(totals[0].title.length>20,'size explanation missing');
for(const total of totals){
 const icon=total.querySelector('svg'),value=total.querySelector('span');
 assert(icon?.getAttribute('aria-label'),'size icon has no accessible name');
 assert(!value.textContent.includes('S3'),'visible size repeats the label');
 const a=icon.getBoundingClientRect(),b=value.getBoundingClientRect();
 assert(Math.abs(a.top+a.height/2-b.top-b.height/2)<1,'size icon and value are misaligned');
 assert(b.left>a.right && b.left-a.right<10,'size icon spacing');
}
for(const c of cards){
 const r=c.getBoundingClientRect();const footer=c.querySelector('footer').getBoundingClientRect();
 const controls=[...c.querySelectorAll('footer a')].map(e=>e.getBoundingClientRect());
 assert(footer.right<=r.right+1 && footer.left>=r.left,'footer overflow');
 assert(Math.abs(controls[0].top+controls[0].height/2-controls[1].top-controls[1].height/2)<1,'card controls misaligned');
 c.querySelector('h2 a').focus();
 assert(c.matches(':focus-within'),'keyboard focus missing');
}
for(let i=1;i<cards.length;i++){
 const a=cards[i-1].getBoundingClientRect(),z=cards[i].getBoundingClientRect();
 if(Math.abs(a.top-z.top)<1)assert(Math.abs(cards[i-1].querySelector('footer').getBoundingClientRect().top-cards[i].querySelector('footer').getBoundingClientRect().top)<1,'footer edges misaligned');
}
`)
				if dir := os.Getenv("FILES_BROWSER_SCREENSHOTS"); dir != "" {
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
					if err = os.WriteFile(filepath.Join(dir, fmt.Sprintf("sizes-%s-%s-%d.png", lang, theme, width)), data, 0600); err != nil {
						t.Fatal(err)
					}
				}
				b.Navigate("https://files.test/directories/" + testOwner + "?lang=" + lang)
				b.Run(`assert(!document.querySelector('.directory-size'),'total leaked into subdirectory listing');`)
			}
		}
	}
	b.AssertNoErrors()
}
