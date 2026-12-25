package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every page must tell the browser not to reuse it: the static files are
// already served that way, and a cached page left over from before an install
// is what makes a dashboard look broken until someone hard-reloads.
func TestPagesAreNotCached(t *testing.T) {
	pages := []string{
		"templates/index.html",
		"templates/host.html",
		"templates/operations.html",
		"templates/hardware.html",
		"templates/packages.html",
		"templates/apidoc.html",
	}
	for _, page := range pages {
		rec := httptest.NewRecorder()
		pageHandler(page, "v1.2.3")(rec, httptest.NewRequest(http.MethodGet, "/", nil))

		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d", page, rec.Code)
			continue
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-cache") {
			t.Errorf("%s: Cache-Control = %q, want no-cache", page, got)
		}
		if !strings.Contains(rec.Body.String(), "v1.2.3") {
			t.Errorf("%s: version not filled in", page)
		}
	}
}
