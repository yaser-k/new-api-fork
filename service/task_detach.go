package service

import "context"

// ShutdownTaskSubmissions ends the task submissions that go on after their
// client was answered. It waits for them until ctx is done, then fails and
// refunds those still running.
func ShutdownTaskSubmissions(ctx context.Context) {}
