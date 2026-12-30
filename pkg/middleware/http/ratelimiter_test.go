package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testDomain = "sp.example.com"

// newLimitedRouter returns a router with a few routes of the gateway, where every limit allows one
// request.
func newLimitedRouter(t *testing.T) *mux.Router {
	t.Helper()
	limit := func(name string) []MemoryLimiterConfig {
		return []MemoryLimiterConfig{{Name: name, RateLimit: 1, RatePeriod: "H"}}
	}
	require.NoError(t, NewAPILimiter(&APILimiterConfig{
		PathPattern: map[string][]MemoryLimiterConfig{
			"GET-^/my file":               limit("File"),
			"GET-^/.+/.+[?]object-meta.*": limit("ObjectMeta"),
			"GET-^/.+[?].*max-keys=1000":  limit("LongList"),
			"GET-^/.+/.+":                 limit("Object"),
			"GET-^/$":                     limit("Buckets"),
		},
		// the empty entry stands for a pattern without a limit
		PathSequence: []string{"", "GET-^/my file", "GET-^/.+/.+[?]object-meta.*", "GET-^/.+[?].*max-keys=1000", "GET-^/.+/.+", "GET-^/$"},
	}))

	ok := func(http.ResponseWriter, *http.Request) {}
	router := mux.NewRouter()
	bucketHost := router.Host("{bucket:.+}." + testDomain).Subrouter()
	router.Path("/my file").HandlerFunc(ok)
	for _, r := range []*mux.Router{bucketHost, router.PathPrefix("/{bucket}").Subrouter()} {
		r.Path("/{object:.+}").Queries("object-meta", "").HandlerFunc(ok)
		r.Path("/{object:.+}").HandlerFunc(ok)
		r.Path("/").HandlerFunc(ok)
	}
	router.Path("/").HandlerFunc(ok)
	router.Use(Limit())
	return router
}

func TestLimit_FollowsTheMatchedRoute(t *testing.T) {
	for name, tt := range map[string]struct{ first, secondHost, second string }{
		"path with a space":                {"/my%20file", testDomain, "/my%20file?a=1"},
		"another parameter first":          {"/bucket/object?object-meta", testDomain, "/bucket/object?a=1&object-meta"},
		"host of a bucket":                 {"/bucket/object?object-meta", "my.bucket." + testDomain, "/object?a=1&object-meta"},
		"parameter that no route needs":    {"/", testDomain, "/?a=1"},
		"another host name":                {"/", "10.0.0.1:9033", "/"},
		"parameter that only a Key names":  {"/bucket/?max-keys=1000", testDomain, "/bucket/?max-keys=1000"},
		"line break in a bucket name":      {"/bucket/object?object-meta", testDomain, "/my%0Abucket/object?a=1&object-meta"},
		"question mark in an object name":  {"/bucket/object", testDomain, "/bucket/a%3Fobject-meta?object-metaX=1"},
		"last Key after one without limit": {"/", testDomain, "/"},
	} {
		t.Run(name, func(t *testing.T) {
			router := newLimitedRouter(t)
			get := func(host, target string) int {
				r := httptest.NewRequest(http.MethodGet, target, http.NoBody)
				r.Host = host
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				return w.Code
			}
			assert.Equal(t, http.StatusOK, get(testDomain, tt.first))
			assert.Equal(t, http.StatusTooManyRequests, get(tt.secondHost, tt.second))
		})
	}
}

func TestLimit_CountsARequestOnceForAPILimits(t *testing.T) {
	two := []MemoryLimiterConfig{{RateLimit: 2, RatePeriod: "H"}}
	require.NoError(t, NewAPILimiter(&APILimiterConfig{
		APILimits: map[string][]MemoryLimiterConfig{testDomain + "-/status": two, testDomain + "-/status?a=1": two},
	}))
	router := mux.NewRouter()
	router.Path("/status").HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	router.Use(Limit())
	for _, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		r := httptest.NewRequest(http.MethodGet, "/status?a=1", http.NoBody)
		r.Host = testDomain
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		assert.Equal(t, want, w.Code)
	}
}

func TestNewAPILimiter_RejectsAnInvalidPathPattern(t *testing.T) {
	err := NewAPILimiter(&APILimiterConfig{PathSequence: []string{"GET-/(view"}})
	assert.ErrorContains(t, err, `invalid Key "/(view" in APIRateLimiter.PathPattern`)
}
