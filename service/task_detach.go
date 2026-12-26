package service

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/bytedance/gopkg/util/gopool"
)

// interruptedSubmissionsWait bounds how long a stopping process waits for the
// refunds of the submissions it interrupted.
const interruptedSubmissionsWait = 10 * time.Second

// detachedSubmissions counts the task submissions that go on after their
// client was answered, so shutdown can wait for them.
var detachedSubmissions struct {
	mu       sync.Mutex
	count    int
	idle     chan struct{} // closed when count drops to zero
	stopping chan struct{} // closed when those running have to end
}

// GoTaskSubmission runs fn, which ends one detached submission, in the
// background. fn must end the submission at once when stopping is closed.
func GoTaskSubmission(fn func(stopping <-chan struct{})) {
	detachedSubmissions.mu.Lock()
	if detachedSubmissions.count == 0 {
		detachedSubmissions.idle = make(chan struct{})
		detachedSubmissions.stopping = make(chan struct{})
	}
	detachedSubmissions.count++
	stopping := detachedSubmissions.stopping
	detachedSubmissions.mu.Unlock()

	gopool.Go(func() {
		defer func() {
			detachedSubmissions.mu.Lock()
			detachedSubmissions.count--
			if detachedSubmissions.count == 0 {
				close(detachedSubmissions.idle)
			}
			detachedSubmissions.mu.Unlock()
		}()
		fn(stopping)
	})
}

// ShutdownTaskSubmissions ends the task submissions that go on after their
// client was answered. It waits for them until ctx is done, then fails and
// refunds those still running. Call it after the HTTP server has shut down
// and before ShutdownAccounting.
func ShutdownTaskSubmissions(ctx context.Context) {
	start := time.Now()
	detachedSubmissions.mu.Lock()
	running, idle, stopping := detachedSubmissions.count, detachedSubmissions.idle, detachedSubmissions.stopping
	detachedSubmissions.mu.Unlock()
	if running == 0 {
		return
	}
	common.SysLog(common.LogText("shutdown: waiting for %d task submissions", running))
	select {
	case <-idle:
		common.SysLog(common.LogText("shutdown: the task submissions ended in %s", time.Since(start)))
		return
	case <-ctx.Done():
	}

	detachedSubmissions.mu.Lock()
	left := detachedSubmissions.count
	select {
	case <-stopping:
	default:
		close(stopping)
	}
	detachedSubmissions.mu.Unlock()
	timer := time.NewTimer(interruptedSubmissionsWait)
	defer timer.Stop()
	select {
	case <-idle:
		common.SysLog(common.LogText("shutdown: interrupted %d task submissions after %s", left, time.Since(start)))
	case <-timer.C:
		common.SysError(common.LogText("shutdown: interrupted task submissions are not refunded yet; the task poller refunds them after their deadline"))
	}
}

// TaskSubmissionEnd is how a detached submission ended.
type TaskSubmissionEnd struct {
	// FailReason is set for every failure. The client reads it.
	FailReason     string
	UpstreamTaskID string
	Data           []byte
	PluginState    []byte
	// Immediate is nil when the upstream only accepted the work: the poller
	// then takes the task over.
	Immediate *relaycommon.TaskInfo
}

// EndTaskSubmission writes the end of a detached submission to its task,
// unless somebody ended the task before. A database that does not answer is
// tried again, since only this goroutine holds the upstream's answer.
func EndTaskSubmission(ctx context.Context, adaptor TaskPollingAdaptor, id int64, end TaskSubmissionEnd) {
	const attempts = 3
	for attempt := range attempts {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		err := endTaskSubmission(ctx, adaptor, id, end)
		if err == nil {
			return
		}
		logger.LogError(ctx, common.LogText("failed to store the end of a task submission, task #%d, attempt %d of %d: %v", id, attempt+1, attempts, err))
	}
}

func endTaskSubmission(ctx context.Context, adaptor TaskPollingAdaptor, id int64, end TaskSubmissionEnd) error {
	var task model.Task
	if err := model.DB.First(&task, id).Error; err != nil {
		return err
	}
	running := task.Status
	if !isNonTerminalPollStatus(running) || task.PrivateData.SubmitDeadline == 0 {
		logger.LogWarn(ctx, common.LogText("task %s was already %s when its submission ended; the late answer changes nothing", task.TaskID, running))
		return nil
	}
	task.PrivateData.SubmitDeadline = 0
	task.PrivateData.UpstreamTaskID = end.UpstreamTaskID
	task.Data = end.Data
	if len(end.PluginState) > 0 {
		task.PrivateData.PluginState = end.PluginState
	}

	var won bool
	var err error
	switch {
	case end.FailReason != "":
		won, err = failSubmittedTask(ctx, &task, end.FailReason)
	case end.Immediate != nil && end.Immediate.Status == model.TaskStatusSuccess:
		task.Status, task.Progress, task.FinishTime = model.TaskStatusSuccess, taskcommon.ProgressComplete, time.Now().Unix()
		task.PrivateData.ResultURL = cmp.Or(end.Immediate.Url, taskcommon.BuildProxyURL(task.TaskID))
		if won, err = task.UpdateWithStatus(running); won {
			finalizeTerminalTask(ctx, adaptor, &task, end.Immediate)
		}
	default:
		if end.Immediate != nil {
			task.Status, task.Progress = model.TaskStatus(end.Immediate.Status), end.Immediate.Progress
		}
		won, err = task.UpdateWithStatus(running)
	}
	if err == nil && !won {
		logger.LogWarn(ctx, common.LogText("task %s ended while its late answer was being stored; the answer changes nothing", task.TaskID))
	}
	return err
}

// failSubmittedTask fails a task whose submission ended without a result and
// refunds it in full. Only the caller that ends the task does so.
func failSubmittedTask(ctx context.Context, task *model.Task, reason string) (bool, error) {
	running := task.Status
	task.Status, task.Progress, task.FinishTime = model.TaskStatusFailure, taskcommon.ProgressComplete, time.Now().Unix()
	task.FailReason = reason
	task.PrivateData.SubmitDeadline = 0
	won, err := task.UpdateWithStatus(running)
	if err != nil || !won {
		return won, err
	}
	perfmetrics.RecordTaskResult(task, nil)
	RefundTaskQuota(ctx, task, reason)
	reportFinalTask(task)
	return true, nil
}
