package updates

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// macUpdateRelaunch 等待旧进程退出且 MyGo 完成应用包替换，再要求系统启动新实例。
// Launch Services 可能仍记录着刚退出的实例，-n 避免启动请求被转给旧实例。
const macUpdateRelaunch = `
pid=$1 bundle=$2 previous=$3
shift 3
trap '' HUP
for ((attempt=0; attempt<600; attempt++)); do
	if ! kill -0 "$pid" 2>/dev/null; then
		current=$(/usr/bin/stat -f '%d:%i' "$bundle" 2>/dev/null)
		if [ -n "$current" ] && [ "$current" != "$previous" ]; then
			exec /usr/bin/open -n "$bundle" "$@"
		fi
	fi
	sleep 0.1
done
echo 'Vela: timed out waiting for the macOS update to install' >&2
exit 1
`

// scheduleMacUpdateRelaunch 在发起正常退出前启动助手，保留原启动参数。
// MyGo 继续负责验签、安装和替换失败时的回滚。
func scheduleMacUpdateRelaunch() error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("读取应用路径: %w", err)
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return fmt.Errorf("解析应用路径: %w", err)
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	if filepath.Ext(bundle) != ".app" {
		return errors.New("无法定位待重启的应用包")
	}
	identity, err := exec.Command("/usr/bin/stat", "-f", "%d:%i", bundle).Output()
	if err != nil {
		return fmt.Errorf("读取待替换的应用包: %w", err)
	}
	args := []string{"-c", macUpdateRelaunch, "vela-update", strconv.Itoa(os.Getpid()), bundle, strings.TrimSpace(string(identity))}
	if len(os.Args) > 1 {
		args = append(append(args, "--args"), os.Args[1:]...)
	}
	cmd := exec.Command("/bin/bash", args...)
	cmd.Stderr = os.Stderr
	if file, ok := log.Writer().(*os.File); ok {
		cmd.Stderr = file
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动更新重启助手: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
