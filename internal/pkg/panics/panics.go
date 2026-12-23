// Package panics turns panics into errors, so that a file or job that hits a
// bug fails on its own instead of stopping the process.
package panics

import (
	"fmt"
	"runtime/debug"

	"github.com/rs/zerolog/log"
)

// Catch recovers a panic of the function that defers it, logs it with its
// stack, and passes it to report as an error. Defer it directly, in every
// goroutine: a panic can only be recovered in the goroutine it happens in. If
// report sends on a channel, defer Catch after the channel's close, so that it
// runs before it.
func Catch(report func(error)) {
	if r := recover(); r != nil {
		log.Error().Interface("panic", r).Bytes("stack", debug.Stack()).Msg("recovered from a panic")
		report(fmt.Errorf("panic: %v", r))
	}
}
