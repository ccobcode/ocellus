//go:build !linux

package main

import "errors"

func block([]string) error { return errors.New("block runs only in a Linux container") }
