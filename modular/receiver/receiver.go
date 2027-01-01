package receiver

import (
	"context"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/util"
)

var _ module.Receiver = &ReceiveModular{}

type ReceiveModular struct {
	baseApp      *gfspapp.GfSpBaseApp
	scope        rcmgr.ResourceScope
	receiveQueue taskqueue.TQueueOnStrategy
	// uploads is locked for reading while a piece of an upload is written, and for writing while the upload is completed
	uploads util.KeyedRWMutex[uploadKey]

	spID uint32
}

// uploadKey names the pieces that this SP receives for one redundancy index of an object.
type uploadKey struct {
	objectID        uint64
	redundancyIndex int32
}

func (r *ReceiveModular) Name() string {
	return module.ReceiveModularName
}

func (r *ReceiveModular) Start(ctx context.Context) error {
	scope, err := r.baseApp.ResourceManager().OpenService(r.Name())
	if err != nil {
		return err
	}
	r.scope = scope
	return nil
}

func (r *ReceiveModular) Stop(ctx context.Context) error {
	r.scope.Release()
	return nil
}

func (r *ReceiveModular) ReserveResource(ctx context.Context, state *rcmgr.ScopeStat) (rcmgr.ResourceScopeSpan, error) {
	span, err := r.scope.BeginSpan()
	if err != nil {
		return nil, err
	}
	err = span.ReserveResources(state)
	if err != nil {
		return nil, err
	}
	return span, nil
}

func (r *ReceiveModular) ReleaseResource(ctx context.Context, span rcmgr.ResourceScopeSpan) {
	span.Done()
}

func (e *ReceiveModular) getSPID() (uint32, error) {
	if e.spID != 0 {
		return e.spID, nil
	}
	spInfo, err := e.baseApp.Consensus().QuerySP(context.Background(), e.baseApp.OperatorAddress())
	if err != nil {
		return 0, err
	}
	e.spID = spInfo.GetId()
	return e.spID, nil
}
