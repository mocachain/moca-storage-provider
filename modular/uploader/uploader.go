package uploader

import (
	"context"
	"sync"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
)

var _ module.Uploader = &UploadModular{}

type UploadModular struct {
	baseApp               *gfspapp.GfSpBaseApp
	scope                 rcmgr.ResourceScope
	uploadQueue           taskqueue.TQueueOnStrategy
	resumeableUploadQueue taskqueue.TQueueOnStrategy

	maxRejectsPerAccount int
	rejectsMux           sync.Mutex
	rejects              map[string]int // number of objects of an owner that are being rejected
}

func (u *UploadModular) Name() string {
	return module.UploadModularName
}

func (u *UploadModular) Start(ctx context.Context) error {
	scope, err := u.baseApp.ResourceManager().OpenService(u.Name())
	if err != nil {
		return err
	}
	u.scope = scope
	return nil
}

func (u *UploadModular) Stop(ctx context.Context) error {
	u.scope.Release()
	return nil
}

func (u *UploadModular) ReserveResource(ctx context.Context, state *rcmgr.ScopeStat) (rcmgr.ResourceScopeSpan, error) {
	span, err := u.scope.BeginSpan()
	if err != nil {
		return nil, err
	}
	err = span.ReserveResources(state)
	if err != nil {
		return nil, err
	}
	return span, nil
}

func (u *UploadModular) ReleaseResource(ctx context.Context, span rcmgr.ResourceScopeSpan) {
	span.Done()
}
