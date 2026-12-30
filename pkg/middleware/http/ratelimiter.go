package http

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"
	"github.com/mocachain/moca-storage-provider/base/types/gfsperrors"
	modelgateway "github.com/mocachain/moca-storage-provider/model/gateway"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	slimiter "github.com/ulule/limiter/v3"
	smemory "github.com/ulule/limiter/v3/drivers/store/memory"
)

const (
	Middleware      = "Middleware"
	MethodSeparator = "-"
)

var ErrTooManyRequest = gfsperrors.Register(Middleware, http.StatusTooManyRequests, 960001, "too many requests, please try it again later")

type KeyToRateLimiterNameCell struct {
	Key    string
	Method string
	Names  []string
}

type IPLimitConfig struct {
	On         bool   `comment:"optional"`
	RateLimit  int    `comment:"optional"`
	RatePeriod string `comment:"optional"`
	// TrustedProxies lists the CIDR blocks or addresses whose X-Forwarded-For
	// entries may be believed. Leave it empty unless this storage provider is
	// behind a proxy it controls: the header is caller-supplied, and honouring it
	// from an untrusted peer lets any caller pick its own rate limit bucket.
	TrustedProxies []string `comment:"optional"`
}

type RateLimiterConfig struct {
	IPLimitCfg  IPLimitConfig
	PathPattern []KeyToRateLimiterNameCell `comment:"optional"`
	HostPattern []KeyToRateLimiterNameCell `comment:"optional"`
	APILimits   []KeyToRateLimiterNameCell `comment:"optional"`
	NameToLimit []MemoryLimiterConfig      `comment:"optional"`
}

type MemoryLimiterConfig struct {
	Name       string // limiter name
	RateLimit  int    // rate
	RatePeriod string // per period
}

type APILimiterConfig struct {
	IPLimitCfg   IPLimitConfig
	PathPattern  map[string][]MemoryLimiterConfig
	PathSequence []string
	APILimits    map[string][]MemoryLimiterConfig // routePrefix-apiName  =>  limit config
	HostPattern  map[string][]MemoryLimiterConfig
	HostSequence []string
}

type rateLimiterWithName struct {
	name        string
	rateLimiter *slimiter.Limiter
}

// pathPattern holds the limits of the requests with one method whose path matches.
type pathPattern struct {
	method string
	path   *regexp.Regexp
	limits []MemoryLimiterConfig
}

type apiLimiter struct {
	store        slimiter.Store
	limiterMap   sync.Map
	pathPatterns []pathPattern
	cfg          APILimiterConfig
	ipResolver   *ipResolver
}

var limiter *apiLimiter

func NewAPILimiter(cfg *APILimiterConfig) error {
	localStore := smemory.NewStoreWithOptions(slimiter.StoreOptions{
		Prefix:          "sp_api_rate_limiter",
		CleanUpInterval: 5 * time.Second,
	})
	resolver, err := newIPResolver(cfg.IPLimitCfg.TrustedProxies)
	if err != nil {
		return err
	}
	limiter = &apiLimiter{
		store:      localStore,
		ipResolver: resolver,
		cfg: APILimiterConfig{
			APILimits:    make(map[string][]MemoryLimiterConfig),
			HostPattern:  make(map[string][]MemoryLimiterConfig),
			HostSequence: cfg.HostSequence,
			IPLimitCfg:   cfg.IPLimitCfg,
		},
	}

	var rate slimiter.Rate

	for _, key := range cfg.PathSequence {
		// a pattern without a method or without a limit is ignored
		method, path, _ := strings.Cut(key, MethodSeparator)
		if path == "" {
			continue
		}
		compiled, err := regexp.Compile("(?s)" + path) // a dot stands for any character
		if err != nil {
			return fmt.Errorf("invalid Key %q in APIRateLimiter.PathPattern: %w", path, err)
		}
		limiter.pathPatterns = append(limiter.pathPatterns, pathPattern{method: method, path: compiled, limits: cfg.PathPattern[key]})
	}

	for k, v := range cfg.HostPattern {
		limiter.cfg.HostPattern[strings.ToLower(k)] = v
	}

	for k, vs := range cfg.APILimits {
		for _, v := range vs {
			rate, err = slimiter.NewRateFromFormatted(fmt.Sprintf("%d-%s", v.RateLimit, v.RatePeriod))
			if err != nil {
				return err
			}

			limiter.limiterMap.Store(strings.ToLower(k), slimiter.New(localStore, rate))
		}
	}

	return nil
}

// requestTexts returns the texts that the limits are looked up with: the path and the query of the
// matched route, and the URL as the client wrote it. A question mark in the path is written as %3f,
// so that only the query of the route follows a question mark.
func requestTexts(r *http.Request) []string {
	routed := strings.ReplaceAll(r.URL.Path, "?", "%3f")
	if queries, _ := mux.CurrentRoute(r).GetQueriesTemplates(); len(queries) > 0 {
		routed += "?" + strings.Join(queries, "&")
	}
	return slices.Compact([]string{strings.ToLower(routed), strings.ToLower(r.RequestURI)})
}

func (a *apiLimiter) findLimiter(r *http.Request) []rateLimiterWithName {
	var result []rateLimiterWithName
	texts := requestTexts(r)
	for _, text := range texts {
		if apiLimit, ok := a.limiterMap.Load(strings.ToLower(r.Host) + "-" + text); ok {
			result = append(result, rateLimiterWithName{
				name:        "",
				rateLimiter: apiLimit.(*slimiter.Limiter),
			})
			break // all entries count under the same name
		}
	}

	var limits []MemoryLimiterConfig
	for i := 0; i < len(a.cfg.HostSequence); i++ {
		hostPatternInSequence := a.cfg.HostSequence[i]
		if regexp.MustCompile(hostPatternInSequence).MatchString(r.Host) {
			limits = append(limits, a.cfg.HostPattern[hostPatternInSequence]...)
		}
	}

	// if it is virtual host style, we need to add the bucket name from host to path for complete path to match pattern
	bucketPath := ""
	if _, err := mux.CurrentRoute(r).GetHostTemplate(); err == nil {
		bucketPath = "/" + strings.ToLower(mux.Vars(r)["bucket"])
	}
	var pathLimits []MemoryLimiterConfig
	for _, text := range texts {
		for _, p := range a.pathPatterns {
			// to find a limiter, the request path and request method shall both match the pattern
			if !strings.EqualFold(p.method, r.Method) || !p.path.MatchString(bucketPath+text) {
				continue
			}
			for _, l := range p.limits {
				if !slices.Contains(pathLimits, l) {
					pathLimits = append(pathLimits, l)
				}
			}
			// we only need to include the rate limiters of the first matching pattern
			break
		}
	}

	for _, l := range append(limits, pathLimits...) {
		rate, err := slimiter.NewRateFromFormatted(fmt.Sprintf("%d-%s", l.RateLimit, l.RatePeriod))
		if err != nil {
			log.Errorw("failed to new rate from formatted", "err", err)
			continue
		}
		result = append(result, rateLimiterWithName{
			name:        l.Name,
			rateLimiter: slimiter.New(a.store, rate),
		})
	}

	return result
}

func (t *apiLimiter) Allow(ctx context.Context, r *http.Request) bool {
	rateLimiterWithNames := t.findLimiter(r)
	if len(rateLimiterWithNames) == 0 {
		return true
	}

	allow := true
	// iterate through all map component, if any one reached limit, record false and continue, so all counters get increased
	for _, rateLimiterWName := range rateLimiterWithNames {
		limiterCtx, _ := t.store.Increment(ctx, rateLimiterWName.name, 1, rateLimiterWName.rateLimiter.Rate)

		if limiterCtx.Reached {
			allow = false
		}
	}
	return allow
}

func (t *apiLimiter) HTTPAllow(ctx context.Context, r *http.Request) bool {
	if !t.cfg.IPLimitCfg.On {
		return true
	}
	key := "ip_" + t.ipResolver.clientIP(r)

	rate, err := slimiter.NewRateFromFormatted(fmt.Sprintf("%d-%s", t.cfg.IPLimitCfg.RateLimit, t.cfg.IPLimitCfg.RatePeriod))
	if err != nil {
		log.Errorw("failed to new rate from formatted", "err", err)
		return true
	}
	limiterCtx, err := t.store.Increment(ctx, key, 1, rate)
	if err != nil {
		return true
	}

	if limiterCtx.Reached {
		return false
	}
	return true
}

func Limit() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !limiter.Allow(context.Background(), r) {
				modelgateway.MakeErrorResponse(w, ErrTooManyRequest)
				return
			}
			if !limiter.HTTPAllow(context.Background(), r) {
				modelgateway.MakeErrorResponse(w, ErrTooManyRequest)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// GetIP returns the address of the peer the request arrived from, ignoring any
// forwarded-for header. Use apiLimiter.clientIP when a trusted proxy list is
// configured.
func GetIP(r *http.Request) string {
	return (&ipResolver{}).clientIP(r)
}
