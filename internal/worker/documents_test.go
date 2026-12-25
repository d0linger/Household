package worker

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type heartbeatProbe struct {
	current bool
	err     error
}

var errProbe = errors.New("transient probe failure")

// One failed heartbeat probe used to cancel a document job, which then failed
// for good as processing_interrupted (G070).
func TestDocumentHeartbeatToleratesTransientErrors(t *testing.T) {
	t.Parallel()
	ok, failed, gone := heartbeatProbe{current: true}, heartbeatProbe{err: errProbe}, heartbeatProbe{}
	tests := []struct {
		name   string
		probes []heartbeatProbe
		want   error // nil: the work keeps running
	}{
		{name: "one failed probe", probes: []heartbeatProbe{failed, ok, ok}},
		{name: "failures apart", probes: []heartbeatProbe{failed, failed, ok, failed, failed, ok}},
		{name: "failures in a row", probes: []heartbeatProbe{ok, failed, failed, failed}, want: errDocumentHeartbeatUnavailable},
		{name: "job no longer current", probes: []heartbeatProbe{ok, gone}, want: errDocumentLeaseLost},
		{name: "no longer current after a failure", probes: []heartbeatProbe{failed, gone}, want: errDocumentLeaseLost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				done, joined := make(chan struct{}), make(chan struct{})
				probed := 0
				go func() {
					defer close(joined)
					documentHeartbeat(ctx, cancel, done, time.Second, func(context.Context) (bool, error) {
						result := ok
						if probed < len(tt.probes) {
							result = tt.probes[probed]
						}
						probed++
						return result.current, result.err
					})
				}()
				time.Sleep(time.Duration(len(tt.probes))*time.Second + time.Millisecond)
				synctest.Wait()
				if got := context.Cause(ctx); !errors.Is(got, tt.want) {
					t.Fatalf("after %d probes: cause %v, want %v", probed, got, tt.want)
				}
				close(done)
				<-joined
			})
		})
	}
}

// A job whose lease could not be confirmed retries with backoff: the error
// goes to the job runner's failJob instead of retiring the job.
func TestInterruptedDocumentJobRetriesWhenTheHeartbeatIsUnavailable(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errDocumentHeartbeatUnavailable)
	if err := (&Worker{}).endInterruptedDocumentJob(ctx, "job", "lease"); !errors.Is(err, errDocumentHeartbeatUnavailable) {
		t.Fatalf("interrupted job ended with %v", err)
	}
}
