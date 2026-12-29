package gfsptqueue

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	corercmgr "github.com/mocachain/moca-storage-provider/core/rcmgr"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// ownedTask is waiting until it is handed out, which counts a retry.
func ownedTask(owner, name string, createTime int64) coretask.Task {
	return &gfsptask.GfSpSealObjectTask{
		ObjectInfo:    &storagetypes.ObjectInfo{Owner: owner, ObjectName: name, Id: sdkmath.NewUint(1)},
		StorageParams: &storagetypes.Params{},
		Task:          &gfsptask.GfSpTask{CreateTime: createTime, MaxRetry: 3},
	}
}

func queueOf(t *testing.T, tasks ...coretask.Task) taskqueue.TQueueOnStrategyWithLimit {
	queue := NewGfSpTQueueWithLimit(t.Name(), len(tasks))
	queue.SetFilterTaskStrategy(func(task coretask.Task) bool { return task.GetRetry() == 0 })
	for _, task := range tasks {
		require.NoError(t, queue.Push(task))
	}
	return queue
}

func nameOf(task coretask.Task) string {
	if task == nil {
		return ""
	}
	return task.(coretask.ObjectTask).GetObjectInfo().GetObjectName()
}

// handOut marks n tasks and returns their names.
func handOut(queue taskqueue.TQueueOnStrategyWithLimit, n int) (names []string) {
	for range n {
		top := nameOf(queue.TopByLimit(&corercmgr.Unlimited{}))
		names = append(names, nameOf(queue.MarkByLimit(&corercmgr.Unlimited{}, func(task coretask.Task) { task.IncRetry() })))
		if names[len(names)-1] != top {
			names = append(names, "not the top task "+top)
		}
	}
	return names
}

func TestGfSpTQueueWithLimit_HandsOutTheOldestFirst(t *testing.T) {
	queue := queueOf(t, ownedTask("a", "third", 30), ownedTask("a", "first", 10), ownedTask("b", "second", 20), ownedTask("b", "also third", 30))
	assert.Equal(t, []string{"first", "second", "also third", "third", ""}, handOut(queue, 5))
	assert.Equal(t, 4, queue.Len(), "a marked task stays in the queue")
}

func TestGfSpTQueueWithLimit_HandsOutATaskOfTheAccountWithTheFewestRunning(t *testing.T) {
	tasks := []coretask.Task{ownedTask("b", "b1", 90), ownedTask("b", "b2", 91), ownedTask("c", "c1", 95)}
	for i, name := range []string{"a1", "a2", "a3", "a4", "a5", "a6"} {
		tasks = append(tasks, ownedTask("a", name, int64(i)))
	}
	queue := queueOf(t, tasks...)
	queue.SetAccountStrategy(func(task coretask.Task) string { return task.(coretask.ObjectTask).GetObjectInfo().GetOwner() })
	assert.Equal(t, []string{"a1", "b1", "c1", "a2", "b2", "a3"}, handOut(queue, 6))

	require.NotNil(t, queue.PopByKey(tasks[3].Key()), "a1 is done")
	require.NoError(t, queue.Push(ownedTask("d", "d1", 99)))
	assert.Equal(t, []string{"d1", "a4", "a5", "a6", ""}, handOut(queue, 5), "a new account, then the rest")
	assert.Equal(t, 9, queue.Len())
}

func TestGfSpTQueueWithLimit_MarkByKey(t *testing.T) {
	task := ownedTask("a", "1", 1)
	queue := queueOf(t, task)
	queue.SetRetireTaskStrategy(func(coretask.Task) bool { return true })
	assert.Equal(t, task, queue.MarkByKey(task.Key(), func(marked coretask.Task) { marked.SetUpdateTime(7) }))
	assert.Equal(t, int64(7), task.GetUpdateTime())
	assert.Equal(t, 1, queue.Len())
	assert.Nil(t, queue.MarkByKey("another", func(coretask.Task) { t.Error("there is no such task") }))
}
