/*
 * Copyright 2022 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

// Package log provides logging utilities with verbosity control.
package log

import (
	"fmt"
	"io"
	"sync"

	"github.com/fatih/color"

	"github.com/go-gremlins/gremlins/internal/configuration"
)

var (
	fgRed    = color.New(color.FgRed).SprintFunc()
	fgYellow = color.New(color.FgYellow).SprintFunc()
)

var mutex = &sync.Mutex{}
var instance *log

// Init initializes a new logger with the given out and eOut io.Writer.
// If no out is  provided the logger behaves as NoOp. The initialized instance
// is a singleton.
//
// If one of the logging methods is called, and the logger hasn't been
// initialized yet, a new logger will be initialized with a noOp out.
func Init(out, eOut io.Writer) {
	if out == nil || eOut == nil {
		return
	}
	if instance == nil {
		mutex.Lock()
		defer mutex.Unlock()
		if instance == nil {
			instance = &log{out: out, eOut: eOut}
		}
	}
}

// InfoToErr sends information to the error writer too, which leaves the
// standard output to a report written there.
func InfoToErr() {
	mutex.Lock()
	defer mutex.Unlock()
	if instance != nil {
		instance.out = instance.eOut
	}
}

// Redirect passes both current writers of the initialised logger (whichever
// InfoToErr chose) through wrap and returns a function that puts the previous
// ones back. It does nothing, and neither does
// the returned function, when the logger isn't initialised.
func Redirect(wrap func(io.Writer) io.Writer) func() {
	mutex.Lock()
	defer mutex.Unlock()
	if instance == nil {
		return func() {}
	}
	prevOut, prevEOut := instance.out, instance.eOut
	instance.out, instance.eOut = wrap(prevOut), wrap(prevEOut)

	return func() {
		mutex.Lock()
		defer mutex.Unlock()
		instance.out, instance.eOut = prevOut, prevEOut
	}
}

// Reset removes the current log instance.
func Reset() {
	instance = nil
}

// Infof logs an information using format.
func Infof(f string, args ...any) {
	if instance == nil {
		return
	}
	instance.writef(f, args...)
}

// Infoln logs an information line.
func Infoln(a any) {
	if instance == nil {
		return
	}
	instance.writeln(a)
}

// Warnf logs a warning using format. It goes to the error writer, so it never
// mixes with a report on the standard output, and is suppressed when silent.
func Warnf(f string, args ...any) {
	if instance == nil || configuration.Get[bool](configuration.GremlinsSilentKey) {
		return
	}
	instance.eWritef("%s: %s", fgYellow("WARNING"), fmt.Sprintf(f, args...))
}

// Errorf logs an error using format.
func Errorf(f string, args ...any) {
	if instance == nil {
		return
	}
	msg := fmt.Sprintf(f, args...)
	instance.eWritef("%s: %s", fgRed("ERROR"), msg)
}

// Errorln logs an error line.
func Errorln(a any) {
	if instance == nil {
		return
	}
	msg := fmt.Sprintf("%s: %s", fgRed("ERROR"), a)
	instance.eWriteln(msg)
}

type log struct {
	out  io.Writer
	eOut io.Writer
}

// writers reads them under the mutex because Redirect may swap them while
// other goroutines log; the writes themselves happen outside it.
func (l *log) writers() (io.Writer, io.Writer) {
	mutex.Lock()
	defer mutex.Unlock()

	return l.out, l.eOut
}

func (l *log) writef(f string, args ...any) {
	if configuration.Get[bool]("silent") {
		return
	}
	out, _ := l.writers()
	_, _ = fmt.Fprintf(out, f, args...)
}

func (l *log) writeln(a any) {
	if configuration.Get[bool]("silent") {
		return
	}
	out, _ := l.writers()
	_, _ = fmt.Fprintln(out, a)
}

func (l *log) eWritef(f string, args ...any) {
	_, eOut := l.writers()
	_, _ = fmt.Fprintf(eOut, f, args...)
}

func (l *log) eWriteln(a any) {
	_, eOut := l.writers()
	_, _ = fmt.Fprintln(eOut, a)
}
