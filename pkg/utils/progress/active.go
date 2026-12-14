// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package progress

import (
	"os"
	"sync"

	"golang.org/x/term"
)

// The bar a failure stops and names. A run has one bar at a time.
var active struct {
	sync.Mutex
	bar *Bar
}

func setActive(b *Bar) {
	active.Lock()
	defer active.Unlock()
	active.bar = b
}

func runningBar() *Bar {
	active.Lock()
	defer active.Unlock()
	if active.bar == nil {
		return nil
	}
	if _, _, finished := active.bar.step(); finished {
		return nil
	}
	return active.bar
}

// CurrentStep names what the running bar is doing: the major step, then the
// long-running substep inside it, if one was started and hasn't finished. It's
// "" without a bar.
func CurrentStep() string {
	b := runningBar()
	if b == nil {
		return ""
	}

	step, running, _ := b.step()
	if running != "" {
		if step != "" {
			step += ": "
		}
		step += running
	}
	return step
}

// StopActive silences the running bar so a failure can print and prompt without the spinner
// writing over it. It clears the spinner's line only on a terminal: in a log file the escape
// code would just be noise.
func StopActive() {
	b := runningBar()
	if b == nil || b.writer == nil {
		return
	}
	if term.IsTerminal(int(os.Stderr.Fd())) {
		b.Pause()
		return
	}
	b.writer.paused.Store(true)
}
