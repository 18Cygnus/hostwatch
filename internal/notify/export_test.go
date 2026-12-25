package notify

import (
	"context"
	"time"
)

func (o *Outbox) Step(ctx context.Context, elapsed time.Duration) {
	for again := true; again; {
		o.pass(ctx, elapsed)
		again = o.flying > 0
		for o.flying > 0 {
			o.finish(ctx, <-o.done, elapsed)
		}
		select {
		case <-o.wake:
			again = true
		default:
		}
	}
}

func (o *Outbox) SendAndForget(ctx context.Context, elapsed time.Duration) {
	o.pass(ctx, elapsed)
	for ; o.flying > 0; o.flying-- {
		<-o.done
	}
}

func (o *Outbox) Pass(ctx context.Context, elapsed time.Duration) { o.pass(ctx, elapsed) }

func (o *Outbox) Finish(ctx context.Context, elapsed time.Duration) {
	for o.flying > 0 {
		o.finish(ctx, <-o.done, elapsed)
	}
}

func (o *Outbox) Recall(ctx context.Context, elapsed time.Duration) { o.recall(ctx, elapsed) }

var Together = together
