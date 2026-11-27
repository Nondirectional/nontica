//go:build !linux && !darwin

package main

import "io"

func platformAutostartSupported() bool { return false }

func platformWriteAutostart(autostartSpec) (autostartState, bool, error) {
	return autostartState{}, false, errAutostartUnsupported
}

func platformRemoveAutostart() (autostartState, bool, error) {
	return autostartState{}, false, errAutostartUnsupported
}

func platformReadAutostart() (autostartState, error) {
	return autostartState{}, errAutostartUnsupported
}

func platformStartAutostart(io.Writer) error { return errAutostartUnsupported }
