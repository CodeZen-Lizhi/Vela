//go:build !darwin

package main

import (
	"os"

	"github.com/CodeZen-Lizhi/vela/internal/privatefs"
)

// copyMigrationData 在受保护的目录内复制数据库及其相关文件。
func copyMigrationData(source, target string) error {
	if err := os.Mkdir(target, 0700); err != nil {
		return err
	}
	if err := privatefs.Protect(target, 0700); err != nil {
		return err
	}
	return os.CopyFS(target, os.DirFS(source))
}
