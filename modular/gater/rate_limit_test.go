package gater

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
