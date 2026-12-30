package gater

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	mwhttp "github.com/mocachain/moca-storage-provider/pkg/middleware/http"
)

func TestNewGateModularSuccess(t *testing.T) {
	app := &gfspapp.GfSpBaseApp{}
	cfg := &gfspconfig.GfSpConfig{}
	result, err := NewGateModular(app, cfg)
	assert.Nil(t, err)
	assert.NotNil(t, result)
}

func TestNewGateModularFailure(t *testing.T) {
	app := &gfspapp.GfSpBaseApp{}
	apiLimits := mwhttp.KeyToRateLimiterNameCell{
		Key:   "test_api_limit",
		Names: []string{"test_api_limit"},
	}
	nameToLimit := mwhttp.MemoryLimiterConfig{
		Name:       "test_api_limit",
		RateLimit:  1,
		RatePeriod: "A",
	}
	apiList := make([]mwhttp.KeyToRateLimiterNameCell, 0)
	apiList = append(apiList, apiLimits)
	nameToLimitList := make([]mwhttp.MemoryLimiterConfig, 0)
	nameToLimitList = append(nameToLimitList, nameToLimit)
	cfg := &gfspconfig.GfSpConfig{
		APIRateLimiter: mwhttp.RateLimiterConfig{
			APILimits:   apiList,
			NameToLimit: nameToLimitList,
		},
	}
	result, err := NewGateModular(app, cfg)
	assert.NotNil(t, err)
	assert.Nil(t, result)
}

func Test_makeAPIRateLimitCfg(t *testing.T) {
	first := mwhttp.MemoryLimiterConfig{Name: "First", RateLimit: 1, RatePeriod: "H"}
	second := mwhttp.MemoryLimiterConfig{Name: "Second", RateLimit: 2, RatePeriod: "S"}
	entry := func(key string, names ...string) []mwhttp.KeyToRateLimiterNameCell {
		return []mwhttp.KeyToRateLimiterNameCell{{Key: "none", Method: "GET", Names: []string{"Third"}}, {Key: key, Method: "GET", Names: names}}
	}
	cfg := mwhttp.RateLimiterConfig{
		IPLimitCfg:  mwhttp.IPLimitConfig{On: true, RateLimit: 3, RatePeriod: "S"},
		PathPattern: entry("^/path", "first", "Second"),
		HostPattern: entry("^host$", "Second", "Fourth"),
		APILimits:   entry("host-/url", "First"),
		NameToLimit: []mwhttp.MemoryLimiterConfig{first, second},
	}
	assert.Equal(t, &mwhttp.APILimiterConfig{
		IPLimitCfg:   cfg.IPLimitCfg,
		PathPattern:  map[string][]mwhttp.MemoryLimiterConfig{"GET-^/path": {first, second}},
		PathSequence: []string{"", "GET-^/path"},
		HostPattern:  map[string][]mwhttp.MemoryLimiterConfig{"^host$": {second}},
		HostSequence: []string{"", "^host$"},
		APILimits:    map[string][]mwhttp.MemoryLimiterConfig{"host-/url": {first}},
	}, makeAPIRateLimitCfg(cfg))
	assert.Equal(t, []string{"Third", "Fourth"}, undefinedLimits(cfg))
}
