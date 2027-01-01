package uploader

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
)

func TestNewUploadModular(t *testing.T) {
	app := &gfspapp.GfSpBaseApp{}
	cfg := &gfspconfig.GfSpConfig{
		Customize: &gfspconfig.Customize{
			NewStrategyTQueueFunc: mockQueueOnStrategy,
		},
	}
	result, err := NewUploadModular(app, cfg)
	assert.Nil(t, err)
	assert.NotNil(t, result)
}

func mockQueueOnStrategy(name string, cap int) taskqueue.TQueueOnStrategy {
	return gfsptqueue.NewGfSpTQueue(name, cap)
}

func TestNewUploadModular_MaxRejectingParallelPerAccount(t *testing.T) {
	for limit, want := range map[int]int{0: DefaultMaxRejectingParallelPerAccount, 1: 1, 90: 90} {
		cfg := &gfspconfig.GfSpConfig{Customize: &gfspconfig.Customize{NewStrategyTQueueFunc: mockQueueOnStrategy}}
		cfg.Parallel.MaxRejectingParallelPerAccount = limit
		result, err := NewUploadModular(&gfspapp.GfSpBaseApp{}, cfg)
		assert.NoError(t, err)
		assert.Equal(t, want, result.(*UploadModular).maxRejectsPerAccount)
	}
	cfg := &gfspconfig.GfSpConfig{}
	cfg.Parallel.MaxRejectingParallelPerAccount = -1
	_, err := NewUploadModular(&gfspapp.GfSpBaseApp{}, cfg)
	assert.ErrorContains(t, err, "MaxRejectingParallelPerAccount")
}
