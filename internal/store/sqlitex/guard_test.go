package sqlitex

import (
	"context"
	"errors"
	"testing"
)

func TestFR_AUTH_08_S4_01_AGuardedContextIsCheckedInTheTransactionUntilOneCommits(t *testing.T) {
	db, err := Open(t.Context(), Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := db.Hostwatch.Writer
	var checks, writes, refusals int
	var answer error
	refused := errors.New("refused")
	ctx := w.GuardFirstCommit(t.Context(), func(context.Context, *Tx) error {
		checks++
		return answer
	}, func(err error) {
		if !errors.Is(err, refused) {
			t.Error(err)
		}
		refusals++
		if err := w.Do(t.Context(), func(*Tx) error { return nil }); err != nil {
			t.Error("the refusal cannot write: ", err)
		}
	})
	write := func(ctx context.Context, result error) error {
		return w.Do(ctx, func(*Tx) error {
			writes++
			return result
		})
	}
	seen := func(what string, got, want error, c, n, r int) {
		t.Helper()
		if !errors.Is(got, want) || checks != c || writes != n || refusals != r {
			t.Fatal(what, got, checks, writes, refusals)
		}
	}

	answer = refused
	seen("refused", write(ctx, nil), refused, 1, 0, 1)
	seen("still armed after a refusal", write(context.WithoutCancel(ctx), nil), refused, 2, 0, 2)
	answer = nil
	failed := errors.New("failed")
	seen("a write that failed", write(ctx, failed), failed, 3, 1, 2)
	if err := db.Metrics.Writer.Do(ctx, func(*Tx) error { return nil }); err != nil || checks != 3 {
		t.Fatal("the other database checks the guard of this one: ", err, checks)
	}
	answer = refused
	seen("unguarded", write(w.Unguarded(ctx), nil), nil, 3, 2, 2)
	seen("armed after a rollback", write(ctx, nil), refused, 4, 2, 3)
	seen("asked and refused", w.Check(ctx), refused, 5, 2, 4)
	answer = nil
	seen("asked and allowed", w.Check(ctx), nil, 6, 2, 4)
	answer = refused
	seen("armed after it was asked", write(ctx, nil), refused, 7, 2, 5)
	answer = nil
	seen("the change", write(ctx, nil), nil, 8, 3, 5)
	answer = refused
	seen("what follows from the change", write(context.WithoutCancel(ctx), nil), nil, 8, 4, 5)
	seen("asked after the change", w.Check(ctx), nil, 8, 4, 5)
}
