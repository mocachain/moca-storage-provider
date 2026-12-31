package gfsptqueue

import (
	"sync"
	"time"

	corercmgr "github.com/mocachain/moca-storage-provider/core/rcmgr"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/util/maps"
)

var (
	_ taskqueue.TQueueWithLimit           = &GfSpTQueueWithLimit{}
	_ taskqueue.TQueueOnStrategyWithLimit = &GfSpTQueueWithLimit{}
)

type GfSpTQueueWithLimit struct {
	name  string
	tasks map[coretask.TKey]coretask.Task
	cap   int
	mux   sync.RWMutex

	gcFunc      func(task2 coretask.Task) bool
	filterFunc  func(task2 coretask.Task) bool
	accountFunc func(coretask.Task) string
}

func NewGfSpTQueueWithLimit(name string, cap int) taskqueue.TQueueOnStrategyWithLimit {
	return &GfSpTQueueWithLimit{
		name:  name,
		cap:   cap,
		tasks: make(map[coretask.TKey]coretask.Task),
	}
}

// Len returns the length of queue.
func (t *GfSpTQueueWithLimit) Len() int {
	t.mux.RLock()
	defer t.mux.RUnlock()
	return len(t.tasks)
}

// Cap returns the capacity of queue.
func (t *GfSpTQueueWithLimit) Cap() int {
	return t.cap
}

// Has returns an indicator whether the task in queue.
func (t *GfSpTQueueWithLimit) Has(key coretask.TKey) bool {
	// maybe gc task, need RWLock, not RLock
	t.mux.Lock()
	startTime := time.Now()
	defer func() {
		t.mux.Unlock()
		metrics.QueueTime.WithLabelValues(t.name + "-has").Observe(time.Since(startTime).Seconds())
	}()
	return t.has(key)
}

func (t *GfSpTQueueWithLimit) TopByLimit(limit corercmgr.Limit) coretask.Task {
	// maybe trigger gc task, need RWLock not RLock
	t.mux.Lock()
	startTime := time.Now()
	defer func() {
		t.mux.Unlock()
		metrics.QueueTime.WithLabelValues(t.name + "-top_by_limit").Observe(time.Since(startTime).Seconds())
	}()
	return t.topByLimit(limit)
}

// PopByLimit pops and returns the top task that the LimitEstimate less than the param in the queue.
func (t *GfSpTQueueWithLimit) PopByLimit(limit corercmgr.Limit) coretask.Task {
	// maybe trigger gc task, need RWLock not RLock
	t.mux.Lock()
	startTime := time.Now()
	defer func() {
		t.mux.Unlock()
		metrics.QueueTime.WithLabelValues(t.name + "-pop_by_limit").Observe(time.Since(startTime).Seconds())
	}()
	task := t.topByLimit(limit)
	if task != nil {
		t.delete(task)
	}
	return task
}

// MarkByLimit calls the func on the task that PopByLimit would pop and returns it. The task stays in the queue.
func (t *GfSpTQueueWithLimit) MarkByLimit(limit corercmgr.Limit, mark func(coretask.Task)) coretask.Task {
	t.mux.Lock()
	startTime := time.Now()
	defer func() {
		t.mux.Unlock()
		metrics.QueueTime.WithLabelValues(t.name + "-mark_by_limit").Observe(time.Since(startTime).Seconds())
	}()
	task := t.topByLimit(limit)
	if task != nil {
		mark(task)
	}
	return task
}

// MarkByKey calls the func on the task with the key and returns it, or nil if there is none. The task stays in the queue,
// and is not retired before the call.
func (t *GfSpTQueueWithLimit) MarkByKey(key coretask.TKey, mark func(coretask.Task)) coretask.Task {
	t.mux.Lock()
	defer t.mux.Unlock()
	task, ok := t.tasks[key]
	if !ok {
		return nil
	}
	mark(task)
	return task
}

// PopByKey pops the task by the task key, if the task does not exist , returns nil.
func (t *GfSpTQueueWithLimit) PopByKey(key coretask.TKey) coretask.Task {
	t.mux.Lock()
	startTime := time.Now()
	defer func() {
		t.mux.Unlock()
		metrics.QueueTime.WithLabelValues(t.name + "-pop_by_key").Observe(time.Since(startTime).Seconds())
	}()
	if !t.has(key) {
		return nil
	}
	task, ok := t.tasks[key]
	if !ok {
		return nil
	}
	t.delete(task)
	return task
}

// Push pushes the task in queue tail, if the queue len greater the capacity, returns error.
func (t *GfSpTQueueWithLimit) Push(task coretask.Task) error {
	t.mux.Lock()
	startTime := time.Now()
	defer func() {
		t.mux.Unlock()
		metrics.QueueTime.WithLabelValues(t.name + "-push").Observe(time.Since(startTime).Seconds())
	}()
	if t.has(task.Key()) {
		return ErrTaskRepeated
	}
	if t.exceed() {
		if t.gcFunc == nil {
			log.Warnw("queue exceed", "queue", t.name, "cap", t.cap, "len", len(t.tasks))
			return ErrTaskQueueExceed
		}
		clear := false
		keys := maps.SortKeys(t.tasks)
		for _, key := range keys {
			if t.gcFunc(t.tasks[key]) {
				t.delete(t.tasks[key])
				clear = true
				// only retire one task
				break
			}
		}
		if !clear {
			log.Warnw("queue exceed", "queue", t.name, "cap", t.cap, "len", len(t.tasks))
			return ErrTaskQueueExceed
		}
	}
	t.add(task)
	return nil
}

func (t *GfSpTQueueWithLimit) exceed() bool {
	return len(t.tasks) >= t.cap
}

func (t *GfSpTQueueWithLimit) add(task coretask.Task) {
	defer func() {
		metrics.QueueSizeGauge.WithLabelValues(t.name).Set(float64(len(t.tasks)))
		metrics.QueueCapGauge.WithLabelValues(t.name).Set(float64(t.cap))
	}()
	if task == nil || t.has(task.Key()) {
		return
	}
	t.tasks[task.Key()] = task
}

func (t *GfSpTQueueWithLimit) delete(task coretask.Task) {
	if task == nil || !t.has(task.Key()) {
		return
	}
	defer func() {
		metrics.QueueSizeGauge.WithLabelValues(t.name).Set(float64(len(t.tasks)))
		metrics.QueueCapGauge.WithLabelValues(t.name).Set(float64(t.cap))
		metrics.TaskInQueueTime.WithLabelValues(t.name).Observe(
			time.Since(time.Unix(task.GetCreateTime(), 0)).Seconds())
	}()
	delete(t.tasks, task.Key())
}

func (t *GfSpTQueueWithLimit) has(key coretask.TKey) bool {
	task, ok := t.tasks[key]
	if ok && t.gcFunc != nil {
		if t.gcFunc(task) {
			delete(t.tasks, task.Key())
			return false
		}
	}
	return ok
}

// topByLimit returns the oldest task that passes the filter and fits the limit. With an account strategy it is the oldest
// one of the account that has the fewest tasks which the filter holds back, for example because an executor works on them.
func (t *GfSpTQueueWithLimit) topByLimit(limit corercmgr.Limit) coretask.Task {
	oldest := make(map[string]coretask.Task)
	held := make(map[string]int)
	for key, task := range t.tasks {
		if t.gcFunc != nil && t.gcFunc(task) {
			delete(t.tasks, key)
			continue
		}
		var account string
		if t.accountFunc != nil {
			account = t.accountFunc(task)
		}
		if t.filterFunc != nil && !t.filterFunc(task) {
			held[account]++
			continue
		}
		if limit.NotLess(task.EstimateLimit()) && (oldest[account] == nil || isOlder(task, oldest[account])) {
			oldest[account] = task
		}
	}
	var top coretask.Task
	var topHeld int
	for account, task := range oldest {
		if top == nil || held[account] < topHeld || held[account] == topHeld && isOlder(task, top) {
			top, topHeld = task, held[account]
		}
	}
	return top
}

func isOlder(a, b coretask.Task) bool {
	if a.GetCreateTime() != b.GetCreateTime() {
		return a.GetCreateTime() < b.GetCreateTime()
	}
	return a.Key() < b.Key()
}

// SetFilterTaskStrategy sets the callback func to filter task for popping or topping.
func (t *GfSpTQueueWithLimit) SetFilterTaskStrategy(filter func(coretask.Task) bool) {
	t.mux.Lock()
	defer t.mux.Unlock()
	t.filterFunc = filter
}

// SetAccountStrategy sets the callback func that returns the account of a task. The top task is then one of the account
// that has the fewest tasks in the queue which the filter holds back.
func (t *GfSpTQueueWithLimit) SetAccountStrategy(account func(coretask.Task) string) {
	t.mux.Lock()
	defer t.mux.Unlock()
	t.accountFunc = account
}

// SetRetireTaskStrategy sets the callback func to retire task, when the queue is full, it will be
// called to retire tasks.
func (t *GfSpTQueueWithLimit) SetRetireTaskStrategy(retire func(coretask.Task) bool) {
	t.mux.Lock()
	defer t.mux.Unlock()
	t.gcFunc = retire
}

// ScanTask scans all tasks, and call the func one by one task.
func (t *GfSpTQueueWithLimit) ScanTask(scan func(coretask.Task)) {
	t.mux.RLock()
	defer t.mux.RUnlock()
	for _, task := range t.tasks {
		scan(task)
	}
}
