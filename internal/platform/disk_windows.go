//go:build windows

package platform

import "golang.org/x/sys/windows"

// DiskFree returns free and total bytes of the volume holding path.
func DiskFree(path string) (free, total uint64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var avail, tot, totFree uint64
	err = windows.GetDiskFreeSpaceEx(p, &avail, &tot, &totFree)
	return avail, tot, err
}
