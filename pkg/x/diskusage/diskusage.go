// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// Package diskusage reads the space of a filesystem on every OS and in wasm.
package diskusage

// Stat is the space of a filesystem, in bytes.
type Stat struct {
	Total uint64
	// Free is the space an unprivileged user can write.
	Free uint64
	Used uint64
}
