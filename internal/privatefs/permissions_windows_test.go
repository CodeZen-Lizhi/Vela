package privatefs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestProtect 检查目录和继承权限的文件都只允许当前用户与系统访问。
func TestProtect(t *testing.T) {
	dir := t.TempDir()
	if err := Protect(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "credential")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{dir, path} {
		descriptor, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := descriptor.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if dacl.AceCount != 2 {
			t.Fatalf("访问控制项数目异常 (%s): %s", name, descriptor.String())
		}
		sddl := descriptor.String()
		if !strings.Contains(sddl, ";;;"+user.User.Sid.String()+")") || !strings.Contains(sddl, ";;;SY)") {
			t.Fatalf("未找到当前用户和系统账户的访问权限 (%s): %s", name, sddl)
		}
	}
}
