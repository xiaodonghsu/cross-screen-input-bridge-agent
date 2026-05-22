//go:build !windows

package main

import "runtime"

func typeText(text string) error {
	return ErrUnsupportedOS(runtime.GOOS)
}

func pressKeys(keys []string) error {
	return ErrUnsupportedOS(runtime.GOOS)
}

type ErrUnsupportedOS string

func (e ErrUnsupportedOS) Error() string {
	return "keyboard simulation is only implemented for Windows, current OS: " + string(e)
}
