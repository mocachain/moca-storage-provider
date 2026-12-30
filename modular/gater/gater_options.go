package gater

import (
	"slices"
	"strings"
	"time"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	mwhttp "github.com/mocachain/moca-storage-provider/pkg/middleware/http"
)

const (
	DefaultGatewayDomainName = "localhost:9133"
	DefaultMaxListReadQuota  = 100
	DefaultMaxPayloadSize    = 2 * 1024 * 1024 * 1024
	DefaultReadHeaderTimeout = 10
	DefaultTransferTimeout   = 180
	DefaultIdleTimeout       = 120
)

func NewGateModular(app *gfspapp.GfSpBaseApp, cfg *gfspconfig.GfSpConfig) (coremodule.Modular, error) {
	gater := &GateModular{baseApp: app}
	if err := defaultGaterOptions(gater, cfg); err != nil {
		return nil, err
	}
	return gater, nil
}

func defaultGaterOptions(gater *GateModular, cfg *gfspconfig.GfSpConfig) error {
	if cfg.Gateway.DomainName == "" {
		cfg.Gateway.DomainName = DefaultGatewayDomainName
	}
	if cfg.Gateway.HTTPAddress == "" {
		cfg.Gateway.HTTPAddress = DefaultGatewayDomainName
	}
	if cfg.Bucket.MaxListReadQuotaNumber == 0 {
		cfg.Bucket.MaxListReadQuotaNumber = DefaultMaxListReadQuota
	}
	if cfg.Bucket.MaxPayloadSize == 0 {
		cfg.Bucket.MaxPayloadSize = DefaultMaxPayloadSize
	}
	if cfg.Gateway.ReadHeaderTimeout == 0 {
		cfg.Gateway.ReadHeaderTimeout = DefaultReadHeaderTimeout
	}
	if cfg.Gateway.TransferTimeout == 0 {
		cfg.Gateway.TransferTimeout = DefaultTransferTimeout
	}
	if cfg.Gateway.IdleTimeout == 0 {
		cfg.Gateway.IdleTimeout = DefaultIdleTimeout
	}
	gater.readHeaderTimeout = time.Duration(cfg.Gateway.ReadHeaderTimeout) * time.Second
	gater.transferTimeout = time.Duration(cfg.Gateway.TransferTimeout) * time.Second
	gater.idleTimeout = time.Duration(cfg.Gateway.IdleTimeout) * time.Second
	gater.maxPayloadSize = cfg.Bucket.MaxPayloadSize
	gater.env = cfg.Env
	gater.domain = cfg.Gateway.DomainName
	gater.httpAddress = cfg.Gateway.HTTPAddress
	gater.maxListReadQuota = cfg.Bucket.MaxListReadQuotaNumber
	gater.statusAllowedAccounts = makeStatusAllowlist(cfg.Gateway.StatusAllowedAccounts)
	gater.requireAuthNonce = cfg.Gateway.RequireAuthNonce
	gater.peerApprovalAuthMode = cfg.Gateway.PeerApprovalAuthMode
	if gater.peerApprovalAuthMode == "" {
		gater.peerApprovalAuthMode = "required"
	}
	for _, name := range undefinedLimits(cfg.APIRateLimiter) {
		log.Errorw("limit is not in APIRateLimiter.NameToLimit and has no effect", "name", name)
	}
	rateCfg := makeAPIRateLimitCfg(cfg.APIRateLimiter)
	if err := mwhttp.NewAPILimiter(rateCfg); err != nil {
		log.Errorw("failed to new api limiter", "err", err)
		return err
	}
	return nil
}

// makeStatusAllowlist normalises the configured accounts for case-insensitive lookup.
func makeStatusAllowlist(accounts []string) map[string]struct{} {
	allowlist := make(map[string]struct{}, len(accounts))
	for _, account := range accounts {
		account = strings.ToLower(strings.TrimSpace(account))
		if account == "" {
			continue
		}
		allowlist[account] = struct{}{}
	}
	return allowlist
}

// undefinedLimits returns the names that the entries use and NameToLimit doesn't define.
func undefinedLimits(cfg mwhttp.RateLimiterConfig) []string {
	var undefined []string
	for _, entry := range slices.Concat(cfg.PathPattern, cfg.HostPattern, cfg.APILimits) {
		for _, name := range entry.Names {
			defined := slices.ContainsFunc(cfg.NameToLimit, func(l mwhttp.MemoryLimiterConfig) bool { return strings.EqualFold(l.Name, name) })
			if !defined && !slices.Contains(undefined, name) {
				undefined = append(undefined, name)
			}
		}
	}
	return undefined
}

func makeAPIRateLimitCfg(cfg mwhttp.RateLimiterConfig) *mwhttp.APILimiterConfig {
	pathPatternMap := make(map[string][]mwhttp.MemoryLimiterConfig)
	pathSequence := make([]string, len(cfg.PathPattern))
	// for each name inside all PathPattern, try match with NameToLimit and get its pairing RateLimit and RatePeriod
	for i, c := range cfg.PathPattern {
		for _, name := range c.Names {
			for _, v := range cfg.NameToLimit {
				if strings.EqualFold(v.Name, name) {
					// pass in method info along with path
					pathWithMethod := c.Method + "-" + c.Key
					pathSequence[i] = pathWithMethod
					pathPatternMap[pathWithMethod] = append(pathPatternMap[pathWithMethod], v)
				}
			}
		}
	}
	patternMap := make(map[string][]mwhttp.MemoryLimiterConfig)
	hostSequence := make([]string, len(cfg.HostPattern))
	// for each name inside all HostPattern, try match with NameToLimit and get its pairing RateLimit and RatePeriod
	for i, c := range cfg.HostPattern {
		for _, name := range c.Names {
			for _, v := range cfg.NameToLimit {
				if strings.EqualFold(v.Name, name) {
					hostSequence[i] = c.Key
					patternMap[c.Key] = append(patternMap[c.Key], v)
				}
			}
		}
	}
	apiLimitsMap := make(map[string][]mwhttp.MemoryLimiterConfig)
	// for each name inside all APILimits, try match with NameToLimit and get its pairing RateLimit and RatePeriod
	for _, c := range cfg.APILimits {
		for _, name := range c.Names {
			for _, v := range cfg.NameToLimit {
				if strings.EqualFold(v.Name, name) {
					apiLimitsMap[c.Key] = append(apiLimitsMap[c.Key], v)
				}
			}
		}
	}
	return &mwhttp.APILimiterConfig{
		PathPattern:  pathPatternMap,
		PathSequence: pathSequence,
		HostPattern:  patternMap,
		HostSequence: hostSequence,
		APILimits:    apiLimitsMap,
		IPLimitCfg:   cfg.IPLimitCfg,
	}
}
