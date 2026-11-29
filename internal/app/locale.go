package app

import (
	"context"
	"net/http"
	"strings"

	"github.com/razzie-cloud/files/internal/web"
)

type languageKey struct{}

func withLanguage(r *http.Request) *http.Request {
	locale := web.SelectLanguage(strings.Join(r.Header.Values("Accept-Language"), ","))
	return r.WithContext(context.WithValue(r.Context(), languageKey{}, locale))
}

func requestLanguage(r *http.Request) web.Language {
	locale, _ := r.Context().Value(languageKey{}).(web.Language)
	return locale
}

func languageHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Language", requestLanguage(r).Tag())
	w.Header().Add("Vary", "Accept-Language")
}

func htmlHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Add("Vary", "HX-Request, HX-Target")
	languageHeaders(w, r)
}

func localizedHTTPError(w http.ResponseWriter, r *http.Request, source string, status int) {
	languageHeaders(w, r)
	http.Error(w, requestLanguage(r).T(source), status)
}

type inputError struct {
	message string
	args    []any
}

func (e inputError) Error() string { return web.Language("").T(e.message, e.args...) }

func invalidInput(message string, args ...any) inputError {
	return inputError{message: message, args: args}
}
