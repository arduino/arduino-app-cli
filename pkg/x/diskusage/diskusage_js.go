// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build js

package diskusage

import (
	"errors"
	"fmt"
	"syscall"
	"syscall/js"
)

// Get returns the space of the filesystem of path, from the statfs of the fs the host gives to
// Go: node's fs, or ZenFS over OPFS in the browser.
func Get(path string) (Stat, error) {
	fs := js.Global().Get("fs")
	if fs.Get("statfs").Type() != js.TypeFunction {
		return Stat{}, errors.New("the filesystem of the host has no statfs")
	}
	type result struct {
		stats js.Value
		err   error
	}
	done := make(chan result, 1)
	callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if jsErr := args[0]; !jsErr.IsNull() && !jsErr.IsUndefined() {
			done <- result{err: jsError(jsErr)}
		} else {
			done <- result{stats: args[1]}
		}
		return nil
	})
	defer callback.Release()
	fs.Call("statfs", path, callback)
	r := <-done
	if r.err != nil {
		return Stat{}, r.err
	}
	// As gopsutil on unix.
	bsize := uint64(r.stats.Get("bsize").Float())
	blocks := uint64(r.stats.Get("blocks").Float())
	return Stat{
		Total: blocks * bsize,
		Free:  uint64(r.stats.Get("bavail").Float()) * bsize,
		Used:  (blocks - uint64(r.stats.Get("bfree").Float())) * bsize,
	}, nil
}

// jsError keeps a missing path a syscall.ENOENT, as on the other OSes.
func jsError(jsErr js.Value) error {
	msg := jsErr.Get("message").String()
	if code := jsErr.Get("code"); code.Type() == js.TypeString && code.String() == "ENOENT" {
		return fmt.Errorf("%s: %w", msg, syscall.ENOENT)
	}
	return errors.New(msg)
}
