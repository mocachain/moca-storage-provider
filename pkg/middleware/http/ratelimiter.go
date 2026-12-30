package http

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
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
	method  string
	path    *regexp.Regexp
	limits  []MemoryLimiterConfig
	ofRoute bool // it is the first one that matches the text of a route
}

// routeMethod is a route together with one of its methods.
type routeMethod struct {
	route  *mux.Route
	method string
}

// hostPattern holds the limits of the requests whose host matches.
type hostPattern struct {
	host   *regexp.Regexp
	limits []MemoryLimiterConfig
}

type apiLimiter struct {
	store        slimiter.Store
	apiLimits    map[string][]MemoryLimiterConfig // host-path in lower case => limits
	hostPatterns []hostPattern
	pathPatterns []pathPattern
	ofRoutes     map[routeMethod]int // index of the path pattern of each route, -1 for none
	ipLimit      IPLimitConfig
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
		ipLimit:    cfg.IPLimitCfg,
		apiLimits:  make(map[string][]MemoryLimiterConfig),
	}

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

	for _, key := range cfg.HostSequence {
		// a pattern without a limit is ignored
		if key == "" {
			continue
		}
		compiled, err := regexp.Compile("(?i)" + key)
		if err != nil {
			return fmt.Errorf("invalid Key %q in APIRateLimiter.HostPattern: %w", key, err)
		}
		limiter.hostPatterns = append(limiter.hostPatterns, hostPattern{host: compiled, limits: cfg.HostPattern[key]})
	}

	for key, limits := range cfg.APILimits {
		limiter.apiLimits[strings.ToLower(key)] = limits
	}

	return checkRates(cfg)
}

func newRate(limit int, period string) (slimiter.Rate, error) {
	return slimiter.NewRateFromFormatted(fmt.Sprintf("%d-%s", limit, period))
}

// checkRates returns an error if the rate of a limit that is in use can't be read.
func checkRates(cfg *APILimiterConfig) error {
	if cfg.IPLimitCfg.On {
		if _, err := newRate(cfg.IPLimitCfg.RateLimit, cfg.IPLimitCfg.RatePeriod); err != nil {
			return fmt.Errorf("invalid rate in APIRateLimiter.IPLimitCfg: %w", err)
		}
	}
	for _, entries := range []map[string][]MemoryLimiterConfig{cfg.PathPattern, cfg.HostPattern, cfg.APILimits} {
		for _, limits := range entries {
			for _, l := range limits {
				if _, err := newRate(l.RateLimit, l.RatePeriod); err != nil {
					return fmt.Errorf("invalid rate of %q in APIRateLimiter.NameToLimit: %w", l.Name, err)
				}
			}
		}
	}
	return nil
}

// routeVariable matches a variable in the template of a route, like {object:.+}.
var routeVariable = regexp.MustCompile(`{([^:{}]+)(:[^{}]*)?}`)

// routeText returns the text that stands for all requests of a route, like
// /{bucket}/{object}?object-meta=. It is the same for the path and for the host of a bucket.
func routeText(route *mux.Route) string {
	text, _ := route.GetPathTemplate() // empty for a route that takes any path on the host of a bucket
	if _, err := route.GetHostTemplate(); err == nil {
		text = "/{bucket}" + text
	}
	if queries, _ := route.GetQueriesTemplates(); len(queries) > 0 {
		text += "?" + strings.Join(queries, "&")
	}
	return strings.ToLower(routeVariable.ReplaceAllString(text, "{$1}"))
}

// assignRoutes looks up the path pattern of each route, and returns the names of the routes without one.
func (a *apiLimiter) assignRoutes(router *mux.Router) ([]string, error) {
	a.ofRoutes = make(map[routeMethod]int)
	var without []string
	err := router.Walk(func(route *mux.Route, _ *mux.Router, _ []*mux.Route) error {
		methods, _ := route.GetMethods() // none for the parent of other routes
		text := routeText(route)
		for _, method := range methods {
			i := slices.IndexFunc(a.pathPatterns, func(p pathPattern) bool {
				return strings.EqualFold(p.method, method) && p.path.MatchString(text)
			})
			a.ofRoutes[routeMethod{route, method}] = i
			if i >= 0 {
				a.pathPatterns[i].ofRoute = true
			} else if !slices.Contains(without, route.GetName()) {
				without = append(without, route.GetName())
			}
		}
		return nil
	})
	return without, err
}

// requestHosts returns the host as the client sent it, and without a port and a final dot, in lower case.
func requestHosts(r *http.Request) []string {
	host := strings.ToLower(r.Host)
	name := strings.TrimSuffix((&url.URL{Host: host}).Hostname(), ".")
	return slices.Compact([]string{host, name})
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

// findLimiter returns the limits of a request. A request counts once for each of them.
func (a *apiLimiter) findLimiter(r *http.Request) []rateLimiterWithName {
	var limits []MemoryLimiterConfig
	add := func(more []MemoryLimiterConfig) {
		for _, l := range more {
			if !slices.Contains(limits, l) {
				limits = append(limits, l)
			}
		}
	}
	texts, hosts := requestTexts(r), requestHosts(r)

	for _, host := range hosts {
		for _, text := range texts {
			add(a.apiLimits[host+"-"+text])
		}
	}

	for _, p := range a.hostPatterns {
		if slices.ContainsFunc(hosts, p.host.MatchString) {
			add(p.limits)
		}
	}

	// if it is virtual host style, we need to add the bucket name from host to path for complete path to match pattern
	bucketPath := ""
	if _, err := mux.CurrentRoute(r).GetHostTemplate(); err == nil {
		bucketPath = "/" + strings.ToLower(mux.Vars(r)["bucket"])
	}
	own, assigned := a.ofRoutes[routeMethod{mux.CurrentRoute(r), r.Method}]
	for _, text := range texts {
		for i, p := range a.pathPatterns {
			// the pattern of a route is for all requests of that route, and for no other request
			if assigned && p.ofRoute && i != own {
				continue
			}
			// to find a limiter, the request path and request method shall both match the pattern
			matches := strings.EqualFold(p.method, r.Method) && p.path.MatchString(bucketPath+text)
			if !matches && !(assigned && i == own) {
				continue
			}
			add(p.limits)
			// we only need to include the rate limiters of the first matching pattern
			break
		}
	}

	var result []rateLimiterWithName
	for _, l := range limits {
		rate, err := newRate(l.RateLimit, l.RatePeriod)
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
	if !t.ipLimit.On {
		return true
	}
	key := "ip_" + t.ipResolver.clientIP(r)

	rate, err := newRate(t.ipLimit.RateLimit, t.ipLimit.RatePeriod)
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

// Limit returns the middleware that applies the limits. The router has to have all its routes.
func Limit(router *mux.Router) func(http.Handler) http.Handler {
	if limiter != nil {
		without, err := limiter.assignRoutes(router)
		if err != nil {
			log.Errorw("failed to look up the limits of the routes", "error", err)
		}
		if len(without) > 0 {
			log.Warnw("routes that no Key in APIRateLimiter.PathPattern matches", "routes", without)
		}
	}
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
