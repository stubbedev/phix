package supervisor

import (
	"math/rand/v2"
	"time"
)

type timer interface {
	Stop() bool
}

type clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) timer
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) AfterFunc(d time.Duration, f func()) timer { return time.AfterFunc(d, f) }

type effects struct {
	clock  clock
	random func(limit time.Duration) time.Duration
	local  *time.Location
}

func systemEffects() effects {
	return effects{
		clock: systemClock{},
		random: func(limit time.Duration) time.Duration {
			if limit <= 0 {
				return 0
			}
			return rand.N(limit) //nolint:gosec
		},
		local: time.Local,
	}
}
