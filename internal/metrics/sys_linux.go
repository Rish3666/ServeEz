//go:build linux

package metrics

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func readLoadAvg1m() (float64, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, err
	}
	fields := floatFields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("cpu load unavailable")
	}
	return fields[0], nil
}

func memPercent() (float64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err == nil {
		if total, avail, ok := parseMemInfo(string(data)); ok && total > 0 {
			if avail > total {
				avail = total
			}
			used := total - avail
			return clamp((float64(used) / float64(total)) * 100), nil
		}
	}
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	if info.Totalram == 0 {
		return 0, errors.New("memory size unavailable")
	}
	avail := info.Freeram + info.Bufferram
	if avail > info.Totalram {
		avail = info.Totalram
	}
	used := info.Totalram - avail
	return clamp((float64(used) / float64(info.Totalram)) * 100), nil
}

func detectMemBytes() (uint64, error) {
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		if total, _, ok := parseMemInfo(string(data)); ok && total > 0 {
			return total, nil
		}
	}
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	unit := uint64(info.Unit)
	if unit == 0 {
		unit = 1
	}
	return uint64(info.Totalram) * unit, nil
}

func parseMemInfo(raw string) (totalBytes uint64, availBytes uint64, ok bool) {
	var totalKB, availKB, freeKB, buffersKB, cachedKB uint64
	var hasTotal, hasAvail bool
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = val
			hasTotal = true
		case "MemAvailable:":
			availKB = val
			hasAvail = true
		case "MemFree:":
			freeKB = val
		case "Buffers:":
			buffersKB = val
		case "Cached:":
			cachedKB = val
		}
	}
	if !hasTotal || totalKB == 0 {
		return 0, 0, false
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	return totalKB * 1024, availKB * 1024, true
}
