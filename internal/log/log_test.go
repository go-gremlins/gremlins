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

package log_test

import (
	"bytes"
	"io"
	"sync"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/log"
)

// TestUninitialised checks that logging before Init does not panic.
func TestUninitialised(*testing.T) {
	log.Reset()

	log.Infof("%s", "test")
	log.Infoln("test")
	log.Errorf("%s", "test")
	log.Errorln("test")
	log.Warnf("%s", "test")
}

// TestInitWithANilWriterStaysSilent checks that Init needs both writers.
func TestInitWithANilWriterStaysSilent(t *testing.T) {
	out, eOut := &bytes.Buffer{}, &bytes.Buffer{}
	for _, writers := range [][2]*bytes.Buffer{{out, nil}, {nil, eOut}} {
		log.Reset()
		log.Init(writer(writers[0]), writer(writers[1]))

		log.Infoln("test")
		log.Errorln("test")
	}
	log.Reset()

	if out.String() != "" || eOut.String() != "" {
		t.Errorf("want nothing written, got %q and %q", out, eOut)
	}
}

// writer keeps a nil buffer a nil io.Writer.
func writer(b *bytes.Buffer) io.Writer {
	if b == nil {
		return nil
	}

	return b
}

func TestLogInfo(t *testing.T) {
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})

	t.Run("Infof", func(t *testing.T) {
		defer out.Reset()

		log.Infof("test %d", 1)

		got := out.String()

		want := "test 1"
		if got != want {
			t.Errorf("want %q, got %q", want, got)
		}
	})

	t.Run("Infoln", func(t *testing.T) {
		defer out.Reset()

		log.Infoln("test test")

		got := out.String()

		want := "test test\n"
		if got != want {
			t.Errorf("want %q, got %q", want, got)
		}
	})
	log.Reset()
}

func TestLogError(t *testing.T) {
	out := &bytes.Buffer{}
	eOut := &bytes.Buffer{}
	log.Init(out, eOut)
	defer log.Reset()

	t.Run("Errorf", func(t *testing.T) {
		defer out.Reset()
		defer eOut.Reset()

		log.Errorf("test %d", 1)

		got := eOut.String()

		want := "ERROR: test 1"
		if got != want {
			t.Errorf("want %q, got %q", want, got)
		}

		got = out.String()
		if got != "" {
			t.Errorf("expected out to be empty, got %s", got)
		}
	})

	t.Run("Errorln", func(t *testing.T) {
		defer out.Reset()
		defer eOut.Reset()

		log.Errorln("test test")

		got := eOut.String()

		want := "ERROR: test test\n"
		if got != want {
			t.Errorf("want %q, got %q", want, got)
		}

		got = out.String()
		if got != "" {
			t.Errorf("expected out to be empty, got %s", got)
		}
	})
}

func TestSilentMode(t *testing.T) {
	viper.Set("silent", true)
	defer viper.Reset()

	sOut := &bytes.Buffer{}
	defer sOut.Reset()
	eOut := &bytes.Buffer{}
	defer eOut.Reset()
	log.Init(sOut, eOut)
	defer log.Reset()

	log.Infof("%s", "test")
	log.Infoln("test")
	log.Errorf("%s\n", "test")
	log.Errorln("test")

	if sOut.String() != "" {
		t.Errorf("expected empty string")
	}
	if eOut.String() != "ERROR: test\nERROR: test\n" {
		t.Log(eOut.String())
		t.Errorf("expected errors to be reported")
	}
}

func TestInfoToErr(t *testing.T) {
	out, eOut := &bytes.Buffer{}, &bytes.Buffer{}
	log.Reset()
	defer log.Reset()
	log.Init(out, eOut)

	log.InfoToErr()
	log.Infoln("info")

	if out.String() != "" || eOut.String() != "info\n" {
		t.Errorf("want the information on the error writer only, got %q and %q", out, eOut)
	}
}

// InfoToErr before Init has no logger to change and must not panic.
func TestInfoToErrUninitialised(*testing.T) {
	log.Reset()

	log.InfoToErr()
}

func TestRedirectSendsOutputToTheNewWritersUntilRestored(t *testing.T) {
	a, b, c, d := &bytes.Buffer{}, &bytes.Buffer{}, &bytes.Buffer{}, &bytes.Buffer{}
	log.Reset()
	t.Cleanup(log.Reset)
	log.Init(a, b)

	restore := log.Redirect(func(w io.Writer) io.Writer {
		if w == io.Writer(a) {
			return c
		}

		return d
	})
	log.Infof("x")
	log.Errorln("y")

	if c.String() != "x" || d.String() != "ERROR: y\n" || a.Len() != 0 || b.Len() != 0 {
		t.Errorf("want output on the new writers only, got %q %q %q %q", a, b, c, d)
	}

	restore()
	log.Infof("z")

	if a.String() != "z" || c.String() != "x" {
		t.Errorf("want output back on the original writer, got %q and %q", a, c)
	}
}

// Redirect before Init has no logger to change and must not panic.
func TestRedirectUninitialised(*testing.T) {
	log.Reset()

	log.Redirect(func(w io.Writer) io.Writer { return w })()
}

// A cancelled run logs from other goroutines while the live view puts the
// writers back, so the writes must not race with Redirect and its restore.
func TestLogWhileRedirecting(t *testing.T) {
	log.Reset()
	t.Cleanup(log.Reset)
	log.Init(io.Discard, io.Discard)

	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			log.Infof("x")
			log.Infoln("x")
			log.Errorf("x")
			log.Errorln("x")
		}
	})
	for range 100 {
		log.Redirect(func(io.Writer) io.Writer { return io.Discard })()
	}
	wg.Wait()
}

func TestLogWarning(t *testing.T) {
	out, eOut := &bytes.Buffer{}, &bytes.Buffer{}
	log.Init(out, eOut)
	defer log.Reset()
	defer viper.Reset()

	log.Warnf("test %d\n", 1)

	if got, want := eOut.String(), "WARNING: test 1\n"; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
	if out.String() != "" {
		t.Errorf("want nothing on the standard output, got %q", out)
	}

	eOut.Reset()
	viper.Set("silent", true)
	log.Warnf("test")

	if eOut.String() != "" {
		t.Errorf("want nothing when silent, got %q", eOut)
	}
}
