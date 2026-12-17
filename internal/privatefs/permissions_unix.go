//go:build unix

package privatefs

import (
	"errors"
	"os"
	"path/filepath"
)

// Protect 限制文件或目录只能由当前所有者访问。
func Protect(path string, mode os.FileMode) error {
	return os.Chmod(path, mode)
}

// Publish 替换目标后同步父目录，持久化目录项。
func Publish(source, target string) error {
	if err := os.Rename(source, target); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
