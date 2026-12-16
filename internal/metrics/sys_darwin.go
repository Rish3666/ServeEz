//go:build darwin

package metrics

import (
	"errors"

	"golang.org/x/sys/unix"
)

func readLoadAvg1m() (float64, error) {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil {
		return 0, err
	}
	return parseSysctlLoadAvg(raw)
}

func memPercent() (float64, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0, err
	}
	pageSize, err := unix.SysctlUint64("hw.pagesize")
	if err != nil {
		return 0, err
	}
	free, _ := unix.SysctlUint64("vm.page_free_count")
	inactive, _ := unix.SysctlUint64("vm.page_inactive_count")
	speculative, _ := unix.SysctlUint64("vm.page_speculative_count")
	freeBytes := (free + inactive + speculative) * pageSize
	if freeBytes > total {
		freeBytes = total
	}
	used := total - freeBytes
	if total == 0 {
		return 0, errors.New("memory size unavailable")
	}
	return clamp((float64(used) / float64(total)) * 100), nil
}

func detectMemBytes() (uint64, error) {
	return unix.SysctlUint64("hw.memsize")
}
