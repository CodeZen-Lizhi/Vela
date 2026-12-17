package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryDataLock 锁定锁文件末尾之外的区间，备份时仍可读取文件，句柄关闭时释放。
func tryDataLock(file *os.File) (busy bool, err error) {
	err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{OffsetHigh: 1})
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION), err
}
