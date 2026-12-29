package business

import (
	"errors"
	"log/slog"
	"time"
)

const (
	// retryAttempts is how often a step is tried before it gives up on a transient error.
	retryAttempts = 3
	// initialWait is the wait after the first transient failure of most steps; the next wait is twice as long.
	initialWait = time.Second
)

var (
	// defaultRetryWaits are the waits between attempts of most steps: one second, then twice as long.
	defaultRetryWaits = [retryAttempts - 1]time.Duration{initialWait, 2 * initialWait}
	// speechRetryWaits are the waits between speech attempts. The speech service sheds load for minutes.
	speechRetryWaits = [retryAttempts - 1]time.Duration{30 * time.Second, 2 * time.Minute}
)

// retryTransient calls the step, and again after a wait when it fails with ErrTransient, up to retryAttempts times.
// waits holds the wait after each failed attempt. Any other error ends it at once. step names the step in the log.
// The Usage is what every attempt consumed, also when the last one failed.
func retryTransient[T any](clock Clock, step string, waits [retryAttempts - 1]time.Duration, call func() (T, Usage, error)) (T, Usage, error) {
	var usage Usage
	for attempt := 1; ; attempt++ {
		result, consumed, err := call()
		usage = usage.Add(consumed)
		if err == nil || !errors.Is(err, ErrTransient) || attempt == retryAttempts {
			return result, usage, err
		}
		wait := waits[attempt-1]
		slog.Warn("Step failed, trying again", "step", step, "attempt", attempt, "of", retryAttempts, "wait", wait, "error", err)
		clock.Sleep(wait)
	}
}
