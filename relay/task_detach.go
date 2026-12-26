package relay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// TaskSubmitDetachUnit is the length of one second of a plugin's submitDetach
// times. Tests shorten it.
var TaskSubmitDetachUnit = time.Second

// taskSubmitDeadlineMargin is how long after its limit a detached submission
// may still be writing its end. The poller ends the task after that.
const taskSubmitDeadlineMargin = 2 * time.Minute

var anyLinkPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)

type taskSubmitAnswer struct {
	reply    *channel.TaskSubmitResponse
	taskErr  *dto.TaskError
	timedOut bool
	panicked any
}

// DetachedTaskSubmission is an upstream request that outlives the request of
// its client. It owns its gin context, relay info and adaptor: whoever
// detached it uses none of them again. Its row belongs to Adopt, a submission
// without a row to Abandon.
type DetachedTaskSubmission struct {
	// Deadline is the time after which nobody can be working on it.
	Deadline time.Time

	context *gin.Context
	info    *relaycommon.RelayInfo
	adaptor channel.TaskAdaptor
	cancel  context.CancelFunc
	answer  chan taskSubmitAnswer
}

// taskSubmitDetachment returns when the client of the adaptor's built
// submission is answered and when the submission ends, both counted from its
// start; zero for a submission the client waits for.
func taskSubmitDetachment(adaptor channel.TaskAdaptor) (after, timeout time.Duration) {
	detachment, ok := adaptor.(channel.TaskSubmitDetachment)
	if !ok {
		return 0, 0
	}
	afterSeconds, timeoutSeconds := detachment.SubmitDetach()
	return time.Duration(afterSeconds) * TaskSubmitDetachUnit, time.Duration(timeoutSeconds) * TaskSubmitDetachUnit
}

// submitDetachableTask sends a built submission in the background and waits
// for its answer until the client's time is over or the client leaves. A
// submission still running then is returned as detached. Without one the
// answer is the attempt's, as if it had been waited for directly.
//
// From a detached or an accepted submission on, c no longer ends with its
// client: the upstream's work is stored and settled whoever is listening.
func submitDetachableTask(c *gin.Context, adaptor channel.TaskAdaptor, info *relaycommon.RelayInfo, requestBody io.Reader, after, timeout time.Duration) (*channel.TaskSubmitResponse, *dto.TaskError, *DetachedTaskSubmission) {
	if err := c.Request.Context().Err(); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "request_cancelled", http.StatusRequestTimeout), nil
	}
	if info.SubmitStartedAt.IsZero() {
		info.SubmitStartedAt = time.Now()
	}
	limit := info.SubmitStartedAt.Add(timeout)
	ctx, cancel := context.WithDeadline(context.WithoutCancel(c.Request.Context()), limit)
	submission := &DetachedTaskSubmission{
		Deadline: limit.Add(taskSubmitDeadlineMargin),
		context:  c.Copy(),
		info:     cloneTaskSubmitInfo(info),
		adaptor:  adaptor,
		cancel:   cancel,
		answer:   make(chan taskSubmitAnswer, 1),
	}
	// The body is built, so the client's own is neither read nor kept.
	submission.context.Request = c.Request.Clone(ctx)
	submission.context.Request.Body = http.NoBody
	delete(submission.context.Keys, common.KeyBodyStorage)
	delete(submission.context.Keys, common.KeyRequestBody)
	adaptor.Init(submission.info)
	go submission.run(requestBody)

	window := time.NewTimer(time.Until(info.SubmitStartedAt.Add(after)))
	defer window.Stop()
	select {
	case answer := <-submission.answer:
		if answer.panicked != nil {
			panic(answer.panicked)
		}
		for _, key := range []string{string(constant.ContextKeyUpstreamRequestOrigin), common.UpstreamRequestIdKey} {
			if value, exists := submission.context.Get(key); exists {
				c.Set(key, value)
			}
		}
		info.RequestPluginRecord = submission.info.RequestPluginRecord
		adaptor.Init(info)
		if answer.taskErr == nil {
			c.Request = c.Request.WithContext(context.WithoutCancel(c.Request.Context()))
		}
		return answer.reply, answer.taskErr, nil
	case <-window.C:
	case <-c.Request.Context().Done():
	}
	c.Request = c.Request.WithContext(context.WithoutCancel(c.Request.Context()))
	return nil, nil, submission
}

// cloneTaskSubmitInfo copies what sending a submission and reading its reply
// write to: the channel's key and the record of the request plugins.
func cloneTaskSubmitInfo(info *relaycommon.RelayInfo) *relaycommon.RelayInfo {
	clone, channelMeta, taskInfo := *info, *info.ChannelMeta, *info.TaskRelayInfo
	clone.ChannelMeta, clone.TaskRelayInfo = &channelMeta, &taskInfo
	clone.RequestPluginRecord = slices.Clone(info.RequestPluginRecord)
	for i := range clone.RequestPluginRecord {
		if headers := clone.RequestPluginRecord[i].Headers; headers != nil {
			copied := *headers
			copied.Overridden = slices.Clone(headers.Overridden)
			clone.RequestPluginRecord[i].Headers = &copied
		}
	}
	return &clone
}

func (s *DetachedTaskSubmission) run(requestBody io.Reader) {
	defer s.cancel()
	var answer taskSubmitAnswer
	defer func() {
		if answer.panicked = recover(); answer.panicked != nil {
			logger.LogError(s.context, common.LogText("task submission panic: %v\n%s", answer.panicked, debug.Stack()))
		}
		s.answer <- answer
	}()
	answer.reply, answer.taskErr = exchangeTaskSubmission(s.context, s.adaptor, s.info, requestBody)
	answer.timedOut = answer.taskErr != nil && errors.Is(s.context.Request.Context().Err(), context.DeadlineExceeded)
}

// Abandon ends a submission whose task could not be stored.
func (s *DetachedTaskSubmission) Abandon() {
	s.cancel()
}

// Adopt ends the stored task with the submission's answer, once, or fails it
// when the process stops first.
func (s *DetachedTaskSubmission) Adopt(task *model.Task) {
	id, taskID := task.ID, task.TaskID
	service.GoTaskSubmission(func(stopping <-chan struct{}) {
		ctx := context.WithoutCancel(s.context.Request.Context())
		end := service.TaskSubmissionEnd{FailReason: "Generation was interrupted"}
		select {
		case answer := <-s.answer:
			end = s.end(taskID, answer)
		case <-stopping:
			select {
			case answer := <-s.answer:
				end = s.end(taskID, answer)
			default:
				s.cancel()
			}
		}
		service.EndTaskSubmission(ctx, s.adaptor, id, end)
	})
}

// end is what an answer means for the stored task. The client reads the fail
// reason, so whatever the host met is one of its own fixed sentences, and the
// server log keeps the detail.
func (s *DetachedTaskSubmission) end(taskID string, answer taskSubmitAnswer) service.TaskSubmissionEnd {
	addresses := common.UpstreamAddresses(s.context)
	switch {
	case answer.panicked != nil:
		return service.TaskSubmissionEnd{FailReason: "Upstream request failed"}
	case answer.taskErr != nil:
		detail := answer.taskErr.Message
		if answer.taskErr.Error != nil {
			detail = answer.taskErr.Error.Error()
		}
		logger.LogError(s.context, common.LogText("task %s failed after its client was answered: status=%d code=%s: %s", taskID,
			answer.taskErr.StatusCode, answer.taskErr.Code, common.LocalLogPreview(common.MaskSensitiveInfo(detail, addresses...))))
		if answer.timedOut {
			return service.TaskSubmissionEnd{FailReason: "Task timed out"}
		}
		return service.TaskSubmissionEnd{FailReason: "Upstream request failed"}
	}
	end := service.TaskSubmissionEnd{
		UpstreamTaskID: answer.reply.UpstreamTaskID,
		Data:           answer.reply.TaskData,
		PluginState:    answer.reply.PluginState,
		Immediate:      answer.reply.Immediate,
	}
	if end.Immediate == nil || end.Immediate.Status != model.TaskStatusFailure {
		return end
	}
	reason := common.MaskSensitiveInfo(anyLinkPattern.ReplaceAllString(end.Immediate.Reason, "***"), addresses...)
	for _, private := range []string{s.info.ApiKey, end.UpstreamTaskID, s.info.UpstreamModelName} {
		if private != "" && private != s.info.OriginModelName {
			reason = strings.ReplaceAll(reason, private, "***")
		}
	}
	end.FailReason = common.PublicErrorText(strings.TrimSpace(reason))
	if end.FailReason == "" {
		end.FailReason = "Upstream request failed"
	}
	return end
}
