package main

import (
	"fmt"
	"os/exec"
)

// copyMigrationData 在支持克隆的卷上沿用 macOS 的写时复制备份。
func copyMigrationData(source, target string) error {
	output, err := exec.Command("cp", "-Rpc", source, target).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, output)
	}
	return nil
}
