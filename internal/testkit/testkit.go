package testkit

import (
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

var Epoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

func NewClock() *clock.Fake { return clock.NewFake(Epoch) }
