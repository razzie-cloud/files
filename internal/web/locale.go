package web

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"

	"golang.org/x/text/language"
)

// Language's zero value uses the English source messages.
type Language string

const Hungarian Language = "hu"

var languageMatcher = language.NewMatcher([]language.Tag{language.English, language.Hungarian})

//go:embed locale/hu.json
var hungarianJSON []byte

var hungarianCatalog = func() map[string]string {
	var catalog map[string]string
	if err := json.Unmarshal(hungarianJSON, &catalog); err != nil {
		panic(err)
	}
	return catalog
}()

//go:embed locale/browser.hu.json
var hungarianBrowserJSON []byte

var hungarianBrowserCatalog = func() string {
	var catalog bytes.Buffer
	if err := json.Compact(&catalog, hungarianBrowserJSON); err != nil {
		panic(err)
	}
	return catalog.String()
}()

func (l Language) BrowserMessages() string {
	if l == Hungarian {
		return hungarianBrowserCatalog
	}
	return "{}"
}

func SelectLanguage(accept string) Language {
	if _, index := language.MatchStrings(languageMatcher, accept); index == 1 {
		return Hungarian
	}
	return ""
}

func (l Language) Tag() string {
	if l == Hungarian {
		return "hu"
	}
	return "en"
}

func (l Language) T(source string, args ...any) string {
	if l == Hungarian {
		if translated := hungarianCatalog[source]; translated != "" {
			source = translated
		}
	}
	if len(args) == 0 {
		return source
	}
	return fmt.Sprintf(source, args...)
}

func (l Language) Count(count int, singular, plural string) string {
	if count == 1 {
		return l.T(singular, count)
	}
	return l.T(plural, count)
}
