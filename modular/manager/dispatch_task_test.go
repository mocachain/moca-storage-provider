package manager

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"

	"github.com/mocachain/moca-storage-provider/base/types/gfsplimit"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// countingTask counts how often its limit is read.
type countingTask struct {
	*gfsptask.GfSpRecoverPieceTask
	reads atomic.Int64
}

func (c *countingTask) EstimateLimit() rcmgr.Limit {
	c.reads.Add(1)
	return c.GfSpRecoverPieceTask.EstimateLimit()
}

func TestManageModular_DispatchTask_OffersARefusedTaskLater(t *testing.T) {
	const segment = 16 << 20
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: segment}}
	newTask := func(id, payloadSize uint64) *gfsptask.GfSpRecoverPieceTask {
		task := &gfsptask.GfSpRecoverPieceTask{}
		task.InitRecoverPieceTask(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(id), PayloadSize: payloadSize},
			params, coretask.DefaultSmallerPriority, 0, -1, segment, 50, 3)
		return task
	}
	ask := func(m *ManageModular, memory int64, wait time.Duration) coretask.Task {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		got, err := m.DispatchTask(ctx, &gfsplimit.GfSpLimit{Memory: memory, Tasks: 1, TasksMediumPriority: 1})
		assert.NoError(t, err)
		return got
	}
	m := setup(t)
	m.taskCh = make(chan coretask.Task, 2)
	large, small := &countingTask{GfSpRecoverPieceTask: newTask(1, segment)}, newTask(2, 10)
	m.taskCh <- large
	m.taskCh <- small

	assert.Equal(t, coretask.Task(small), ask(m, segment, time.Second), "the task behind the refused one")
	assert.Nil(t, ask(m, segment, refusedTaskWaitTime/2))
	assert.LessOrEqual(t, large.reads.Load(), int64(2), "refused once: one comparison and one log line")
	assert.Equal(t, coretask.Task(large), ask(m, 2*segment, 10*refusedTaskWaitTime), "an executor with more room")
}
