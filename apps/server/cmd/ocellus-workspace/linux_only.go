//go:build !linux

package main

import (
	"errors"
	"os"
)

func block([]string) error { return errors.New("block runs only in a Linux container") }

func tunSetup() error { return errors.New("tun-setup runs only in a Linux container") }

func attachTun() (*os.File, error) { return nil, nil }
