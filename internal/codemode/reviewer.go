package codemode

import "context"

// CommandReviewer is the POL-3 auto-mode reviewer hook for commands Code Mode
// runs on the model's behalf. The RPC bridge consults it for every nested
// run_command call (from pipeline steps and sandboxed scripts alike) after
// the policy gate allows the call and before it is dispatched. A non-nil
// error refuses the command; the error text is returned to the script.
type CommandReviewer func(ctx context.Context, command string) error

type commandReviewerKey struct{}

// WithCommandReviewer returns a child of ctx carrying r. Runner.Run and
// StartRPCServer pick it up from the ctx they are given, so the host runtime
// can attach the auto-mode reviewer per call without changing Config wiring.
// A nil r returns ctx unchanged.
func WithCommandReviewer(ctx context.Context, r CommandReviewer) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, commandReviewerKey{}, r)
}

// CommandReviewerFrom returns the reviewer attached to ctx by
// WithCommandReviewer, or nil when none is attached.
func CommandReviewerFrom(ctx context.Context) CommandReviewer {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(commandReviewerKey{}).(CommandReviewer)
	return r
}
