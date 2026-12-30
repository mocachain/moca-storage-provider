package gater

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	mwhttp "github.com/mocachain/moca-storage-provider/pkg/middleware/http"
)

// readmeRateLimits returns the limits of the example configuration in the README, where every limit
// allows one request.
func readmeRateLimits(t *testing.T) mwhttp.RateLimiterConfig {
	t.Helper()
	readme, err := os.ReadFile("../../README.md")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(readme), "\n[APIRateLimiter]\n")
	require.True(t, ok)
	section, _, ok = strings.Cut(section, "\n[APIRateLimiter.IPLimitCfg]\n")
	require.True(t, ok)
	var cfg mwhttp.RateLimiterConfig
	require.NoError(t, toml.Unmarshal([]byte(section), &cfg))
	for i := range cfg.NameToLimit {
		cfg.NameToLimit[i].RateLimit, cfg.NameToLimit[i].RatePeriod = 1, "H"
	}
	return cfg
}

// TestRateLimits_CountEveryFormOfARequest sends a request, and then the same one in another form,
// which has to count for the same limit.
func TestRateLimits_CountEveryFormOfARequest(t *testing.T) {
	const (
		domain     = "sp.example.com"
		bucketHost = "bucket." + domain
		records    = "list-read-record&max-records=1&start-timestamp=1&end-timestamp=2"
	)
	cfg := readmeRateLimits(t)
	require.Empty(t, undefinedLimits(cfg))
	type form struct{ host, target string }
	for _, tt := range []struct {
		route, method, first string
		forms                []form
	}{
		{getBucketMetaRouterName, http.MethodGet, "/bucket?bucket-meta", []form{
			{domain, "/bucket/?bucket-meta"},
			{domain, "/bucket/x?a=1&bucket-meta"},
			{domain, "/bucket?a=1&%62ucket-meta"},
			{domain, "/bucket/x%0A?a=1&bucket-meta"},
			{domain, "/my%0Abucket?a=1&bucket-meta"},
			{domain, "/bucket/view/a/b?bucket-meta"},
			{bucketHost, "/?bucket-meta"},
			{bucketHost, "/x%0A?a=1&bucket-meta"},
		}},
		{getBucketReadQuotaRouterName, http.MethodGet, "/bucket?read-quota&year-month=2026-01", []form{
			{domain, "/bucket/?year-month=2026-01&read-quota"},
			{domain, "/bucket/%0A?a=1&read-quota&year-month=2026-01"},
			{bucketHost, "/%0A?a=1&read-quota&year-month=2026-01"},
		}},
		{listBucketReadRecordRouterName, http.MethodGet, "/bucket?" + records, []form{
			{domain, "/bucket/?a=1&" + records},
			{domain, "/my%0Abucket?a=1&" + records},
			{bucketHost, "/?" + records},
		}},
		{getObjectMetaRouterName, http.MethodGet, "/bucket/object?object-meta", []form{
			{domain, "/my%0Abucket/object?a=1&object-meta"},
			{bucketHost, "/status?a=1&object-meta"},
		}},
		{queryResumeOffsetName, http.MethodGet, "/bucket/object?upload-context", []form{
			{domain, "/my%0Abucket/object?a=1&upload-context"},
		}},
		{resumablePutObjectRouterName, http.MethodPost, "/bucket/object?offset=0&complete=true", []form{
			{domain, "/my%0Abucket/object?a=1&complete=true&offset=0"},
			{bucketHost, "/auth/update_key?a=1&offset=0&complete=true"},
			{domain, "/auth/update_key/x?offset=0&complete=true"},
		}},
		// the names of a bucket and its objects that are like the path of another route
		{putObjectRouterName, http.MethodPut, "/bucket/object", []form{
			{domain, "/moca/receiver/v1/replicate-piece/x"},
			{domain, "/Moca/receiver/v1/replicate-piece"},
			{"moca." + domain, "/receiver/v1/replicate-piece"},
		}},
		{getObjectRouterName, http.MethodGet, "/bucket/object", []form{
			{domain, "/status/x"},
			{domain, "/Moca/recovery/v1/get-piece"},
			{domain, "/Permission/a/b/c"},
			{domain, "/View/b/o"},
			{"moca." + domain, "/recovery/v1/get-piece"},
			{"auth." + domain, "/request_nonce"},
			{"download." + domain, "/b/o"},
		}},
		{getObjectMetaRouterName, http.MethodGet, "/bucket/object?object-meta", []form{
			{domain, "/moca/recovery/v1/get-piece/x?object-meta"},
			{domain, "/view/x?object-meta"},
			{"status." + domain, "/x?object-meta"},
		}},
		{getBucketMetaRouterName, http.MethodGet, "/bucket?bucket-meta", []form{
			{domain, "/status/?bucket-meta"},
		}},
		{queryUploadProgressRouterName, http.MethodGet, "/bucket/object?upload-progress", []form{
			{domain, "/status/x?upload-progress"},
		}},
	} {
		for _, second := range tt.forms {
			t.Run(tt.route+" "+second.host+second.target, func(t *testing.T) {
				require.NoError(t, mwhttp.NewAPILimiter(makeAPIRateLimitCfg(cfg)))
				router := mux.NewRouter().SkipClean(true)
				(&GateModular{domain: domain}).RegisterHandler(router)
				var route string
				router.Use(func(http.Handler) http.Handler { // stands for the handlers of the gateway
					return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { route = mux.CurrentRoute(r).GetName() })
				})
				send := func(host, target string) int {
					r := httptest.NewRequest(tt.method, target, http.NoBody)
					r.Host = host
					match := &mux.RouteMatch{}
					require.True(t, router.Match(r, match))
					assert.Equal(t, tt.route, match.Route.GetName())
					w := httptest.NewRecorder()
					router.ServeHTTP(w, r)
					return w.Code
				}
				assert.Equal(t, http.StatusOK, send(domain, tt.first))
				assert.Equal(t, tt.route, route)
				assert.Equal(t, http.StatusTooManyRequests, send(second.host, second.target))
			})
		}
	}
}

// TestRateLimits_KeepBucketsApartFromFixedRoutes sends a request to a bucket with the name of a fixed
// route, which doesn't count for the limit of that route.
func TestRateLimits_KeepBucketsApartFromFixedRoutes(t *testing.T) {
	const domain = "sp.example.com"
	for _, fixed := range []struct{ method, bucket, route string }{
		{http.MethodGet, "/status/x", StatusPath},
		{http.MethodPut, "/moca/receiver/v1/replicate-piece/x", ReplicateObjectPiecePath},
		{http.MethodGet, "/moca/recovery/v1/get-piece/x", RecoverObjectPiecePath},
		{http.MethodGet, "/auth/request_nonce/x", AuthRequestNoncePath},
		{http.MethodPost, "/auth/update_key/x?offset=0&complete=true", AuthUpdateKeyPath},
	} {
		t.Run(fixed.route, func(t *testing.T) {
			require.NoError(t, mwhttp.NewAPILimiter(makeAPIRateLimitCfg(readmeRateLimits(t))))
			router := mux.NewRouter().SkipClean(true)
			(&GateModular{domain: domain}).RegisterHandler(router)
			router.Use(func(http.Handler) http.Handler { return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}) })
			for _, target := range []string{fixed.bucket, fixed.route} {
				r := httptest.NewRequest(fixed.method, target, http.NoBody)
				r.Host = domain
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				assert.Equal(t, http.StatusOK, w.Code, target)
			}
		})
	}
}

// limitNames has the limits of the routes whose limit isn't named like the route.
var limitNames = map[string]string{
	requestNonceRouterName:        "GetRequestNonce",
	recoveryPieceRouterName:       "RecoveryPiece",
	queryResumeOffsetName:         "QueryResumeOffset",
	listObjectsByBucketRouterName: "ListObjectsByBucket",
	delegatePutObjectRouterName:   putObjectRouterName, // an upload like the other one
	healthCheckRouterName:         "",                  // a load balancer always gets an answer
}

// TestRateLimits_CoverEveryRoute sends each route two requests: where only its own limit allows a
// single one, and where every other limit does. The routes that a mainnet gateway doesn't have share
// one limit.
func TestRateLimits_CoverEveryRoute(t *testing.T) {
	newRouter := func(t *testing.T, env string, allowed func(limit string) int) *mux.Router {
		cfg := readmeRateLimits(t)
		for i := range cfg.NameToLimit {
			cfg.NameToLimit[i].RateLimit = allowed(cfg.NameToLimit[i].Name)
		}
		require.NoError(t, mwhttp.NewAPILimiter(makeAPIRateLimitCfg(cfg)))
		router := mux.NewRouter().SkipClean(true)
		(&GateModular{domain: "sp.example.com", env: env}).RegisterHandler(router)
		return router
	}
	many := func(string) int { return 1000 }
	variable := regexp.MustCompile(`{[^{}]+}`)
	mainnet := make(map[string]bool)
	for _, env := range []string{gfspapp.EnvMainnet, gfspapp.EnvDevnet} {
		require.NoError(t, newRouter(t, env, many).Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
			methods, _ := route.GetMethods()
			if len(methods) == 0 { // the parent of other routes
				return nil
			}
			name := route.GetName()
			if env == gfspapp.EnvMainnet {
				mainnet[name] = true
			}
			limit, ok := limitNames[name]
			if !ok {
				limit = name
			}
			if !mainnet[name] {
				limit = "OtherQueries"
			}
			host, _ := route.GetHostTemplate()
			path, _ := route.GetPathTemplate()
			queries, _ := route.GetQueriesTemplates()
			target := "/" + strings.TrimPrefix(path, "/") + "?" + strings.Join(queries, "&")
			send := func(t *testing.T, router *mux.Router, want int) {
				r := httptest.NewRequest(methods[0], variable.ReplaceAllString(target, "1"), http.NoBody)
				r.Host = variable.ReplaceAllString(host, "1")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				assert.Equal(t, want, w.Code)
			}
			for own, second := range map[bool]int{true: http.StatusTooManyRequests, false: http.StatusOK} {
				if own && limit == "" {
					continue
				}
				t.Run(fmt.Sprintf("%s %s %s%s own=%t", env, name, host, path, own), func(t *testing.T) {
					router := newRouter(t, env, func(l string) int {
						if strings.EqualFold(l, limit) == own {
							return 1
						}
						return 1000
					})
					router.Use(func(http.Handler) http.Handler { // stands for the handlers of the gateway
						return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
							assert.Equal(t, name, mux.CurrentRoute(r).GetName())
						})
					})
					send(t, router, http.StatusOK)
					send(t, router, second)
				})
			}
			return nil
		}))
	}
}
