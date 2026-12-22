// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !js

package diskusage

import "github.com/shirou/gopsutil/v4/disk"

// Get returns the space of the filesystem of path.
func Get(path string) (Stat, error) {
	usage, err := disk.Usage(path)
	if err != nil {
		return Stat{}, err
	}
	return Stat{Total: usage.Total, Free: usage.Free, Used: usage.Used}, nil
}
