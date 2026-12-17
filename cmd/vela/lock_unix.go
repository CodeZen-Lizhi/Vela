//go:build unix

package main

import (
	"errors"
	"os"
	"syscall"
)

// tryDataLock 尝试独占锁定文件，句柄关闭时释放。
func tryDataLock(file *os.File) (busy bool, err error) {
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	return errors.Is(err, syscall.EWOULDBLOCK), err
}
