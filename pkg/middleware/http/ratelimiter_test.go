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
			"GET-^/own-bucket/.+":         limit("OwnBucket"),
			"GET-^/.+/.+[?]object-meta.*": limit("ObjectMeta"),
			"GET-^/.+[?].*max-keys=1000":  limit("LongList"),
			"GET-^/.+/.+":                 limit("Object"),
			"GET-^/$":                     limit("Buckets"),
		},
		// the empty entry stands for a pattern without a limit
		PathSequence: []string{"", "GET-^/my file", "GET-^/own-bucket/.+", "GET-^/.+/.+[?]object-meta.*", "GET-^/.+[?].*max-keys=1000", "GET-^/.+/.+", "GET-^/$"},
	}))

	ok := func(http.ResponseWriter, *http.Request) {}
	router := mux.NewRouter()
	bucketHost := router.Host("{bucket:.+}." + testDomain).Subrouter()
	router.Path("/my file").Methods(http.MethodGet).HandlerFunc(ok)
	for _, r := range []*mux.Router{bucketHost, router.PathPrefix("/{bucket}").Subrouter()} {
		r.Path("/{object:.+}").Methods(http.MethodGet).Queries("object-meta", "").HandlerFunc(ok)
		r.Path("/{object:.+}").Methods(http.MethodGet).HandlerFunc(ok)
		r.Path("/").Name("List").Methods(http.MethodGet).HandlerFunc(ok)
	}
	router.Path("/").Methods(http.MethodGet).HandlerFunc(ok)
	router.Use(Limit(router))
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
		"bucket named like a fixed route":  {"/bucket/object", testDomain, "/my%20file/object"},
		"object that completes a route":    {"/bucket/object", "my file." + testDomain, "/object"},
		"Key of one bucket":                {"/own-bucket/object", "own-bucket." + testDomain, "/a?object-meta"},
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

func TestLimit_KeepsOtherRequestsApart(t *testing.T) {
	for name, tt := range map[string]struct{ first, second string }{
		"bucket named like a fixed route": {"/my%20file/object", "/my%20file"},
		"Key of one bucket":               {"/own-bucket/object", "/bucket/object"},
	} {
		t.Run(name, func(t *testing.T) {
			router := newLimitedRouter(t)
			for _, target := range []string{tt.first, tt.second} {
				r := httptest.NewRequest(http.MethodGet, target, http.NoBody)
				r.Host = testDomain
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				assert.Equal(t, http.StatusOK, w.Code, target)
			}
		})
	}
}

func TestAssignRoutes_ReturnsRoutesWithoutKey(t *testing.T) {
	router := newLimitedRouter(t) // no Key matches /{bucket}/
	without, err := limiter.assignRoutes(router)
	assert.NoError(t, err)
	assert.Equal(t, []string{"List"}, without)
}

// Every limit allows two requests. The host limit is for sp.example.com and the hosts of its buckets.
func TestLimit_FollowsHostsAndNames(t *testing.T) {
	limit := func(name string) []MemoryLimiterConfig {
		return []MemoryLimiterConfig{{Name: name, RateLimit: 2, RatePeriod: "H"}}
	}
	other := "127.0.0.1:9033"
	for name, tt := range map[string]struct {
		cfg     APILimiterConfig
		allowed [][2]string // host and URL of requests before the last one
		refused [2]string
	}{
		"host with other letters": {
			cfg:     APILimiterConfig{HostSequence: []string{"", "^(.+[.])?sp[.]Example[.]com$"}, HostPattern: map[string][]MemoryLimiterConfig{"^(.+[.])?sp[.]Example[.]com$": limit("Host")}},
			allowed: [][2]string{{testDomain, "/status"}, {other, "/status"}, {"SP.example.COM", "/status"}}, refused: [2]string{testDomain, "/status"},
		},
		"host with a port or a final dot": {
			cfg:     APILimiterConfig{HostSequence: []string{"^sp[.]example[.]com$"}, HostPattern: map[string][]MemoryLimiterConfig{"^sp[.]example[.]com$": limit("Host")}},
			allowed: [][2]string{{testDomain + ":443", "/status"}, {testDomain + ".", "/status"}}, refused: [2]string{testDomain + ".:443", "/status"},
		},
		"host with a port in the Key": {
			cfg:     APILimiterConfig{HostSequence: []string{":9033$"}, HostPattern: map[string][]MemoryLimiterConfig{":9033$": limit("Host")}},
			allowed: [][2]string{{other, "/status"}, {testDomain, "/status"}, {other, "/status"}}, refused: [2]string{other, "/status"},
		},
		"URL of a host with a port": {
			cfg:     APILimiterConfig{APILimits: map[string][]MemoryLimiterConfig{"SP.example.com-/status": limit("Status")}},
			allowed: [][2]string{{testDomain, "/status"}, {testDomain + ":443", "/status"}}, refused: [2]string{"SP.example.com.", "/status"},
		},
		"URL with two entries of one limit": {
			cfg:     APILimiterConfig{APILimits: map[string][]MemoryLimiterConfig{testDomain + "-/status": limit("Status"), testDomain + "-/status?a=1": limit("Status")}},
			allowed: [][2]string{{testDomain, "/status?a=1"}, {testDomain, "/status?a=1"}}, refused: [2]string{testDomain, "/status?a=1"},
		},
		"URLs with a limit each": {
			cfg:     APILimiterConfig{APILimits: map[string][]MemoryLimiterConfig{testDomain + "-/status": limit("Status"), testDomain + "-/health": limit("Health")}},
			allowed: [][2]string{{testDomain, "/status"}, {testDomain, "/status"}, {testDomain, "/health"}, {testDomain, "/health"}}, refused: [2]string{testDomain, "/health"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, NewAPILimiter(&tt.cfg))
			router := mux.NewRouter()
			for _, path := range []string{"/status", "/health"} {
				router.Path(path).HandlerFunc(func(http.ResponseWriter, *http.Request) {})
			}
			router.Use(Limit(router))
			get := func(request [2]string) int {
				r := httptest.NewRequest(http.MethodGet, request[1], http.NoBody)
				r.Host = request[0]
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				return w.Code
			}
			for _, request := range tt.allowed {
				assert.Equal(t, http.StatusOK, get(request), request)
			}
			assert.Equal(t, http.StatusTooManyRequests, get(tt.refused))
		})
	}
}

func TestNewAPILimiter_RejectsAnInvalidPattern(t *testing.T) {
	err := NewAPILimiter(&APILimiterConfig{PathSequence: []string{"GET-/(view"}})
	assert.ErrorContains(t, err, `invalid Key "/(view" in APIRateLimiter.PathPattern`)
	err = NewAPILimiter(&APILimiterConfig{HostSequence: []string{"(sp"}})
	assert.ErrorContains(t, err, `invalid Key "(sp" in APIRateLimiter.HostPattern`)
}

func TestNewAPILimiter_RejectsAnInvalidRate(t *testing.T) {
	yearly := map[string][]MemoryLimiterConfig{"GET-^/status": {{Name: "Yearly", RateLimit: 1, RatePeriod: "Y"}}}
	for name, cfg := range map[string]*APILimiterConfig{
		"path": {PathPattern: yearly}, "host": {HostPattern: yearly}, "URL": {APILimits: yearly},
	} {
		assert.ErrorContains(t, NewAPILimiter(cfg), `invalid rate of "Yearly" in APIRateLimiter.NameToLimit`, name)
	}
	assert.ErrorContains(t, NewAPILimiter(&APILimiterConfig{IPLimitCfg: IPLimitConfig{On: true, RateLimit: 1}}), "invalid rate in APIRateLimiter.IPLimitCfg")
	assert.NoError(t, NewAPILimiter(&APILimiterConfig{IPLimitCfg: IPLimitConfig{RateLimit: 1}}))
}
