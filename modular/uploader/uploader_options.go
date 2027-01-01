package uploader

import (
	"fmt"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
)

const (
	// DefaultUploadObjectParallelPerNode defines the default max parallel of uploading
	// object per uploader.
	DefaultUploadObjectParallelPerNode = 10240
	// DefaultMaxRejectingParallelPerAccount defines the default max number of objects of one owner that an uploader
	// rejects on chain at a time.
	DefaultMaxRejectingParallelPerAccount = 4
	// RejectUnSealObjectRetry defines the retry number of sending reject unseal object tx.
	RejectUnSealObjectRetry = 3
	// RejectUnSealObjectTimeout defines the timeout of sending reject unseal object tx.
	RejectUnSealObjectTimeout = 3
	// is not rejected, it is judged failed to reject unseal object on moca.
	DefaultListenRejectUnSealTimeoutHeight int = 10
)

func NewUploadModular(app *gfspapp.GfSpBaseApp, cfg *gfspconfig.GfSpConfig) (coremodule.Modular, error) {
	if cfg.Parallel.MaxRejectingParallelPerAccount < 0 {
		return nil, fmt.Errorf("MaxRejectingParallelPerAccount is negative: %d", cfg.Parallel.MaxRejectingParallelPerAccount)
	}
	uploader := &UploadModular{baseApp: app}
	defaultUploaderOptions(uploader, cfg)
	return uploader, nil
}

func defaultUploaderOptions(uploader *UploadModular, cfg *gfspconfig.GfSpConfig) {
	if cfg.Parallel.UploadObjectParallelPerNode == 0 {
		cfg.Parallel.UploadObjectParallelPerNode = DefaultUploadObjectParallelPerNode
	}
	if cfg.Parallel.MaxRejectingParallelPerAccount == 0 {
		cfg.Parallel.MaxRejectingParallelPerAccount = DefaultMaxRejectingParallelPerAccount
	}
	uploader.maxRejectsPerAccount = cfg.Parallel.MaxRejectingParallelPerAccount
	uploader.uploadQueue = cfg.Customize.NewStrategyTQueueFunc(
		uploader.Name()+"-upload-object", cfg.Parallel.UploadObjectParallelPerNode)
	uploader.resumeableUploadQueue = cfg.Customize.NewStrategyTQueueFunc(
		uploader.Name()+"-upload-resumable-object", cfg.Parallel.UploadObjectParallelPerNode)
}
