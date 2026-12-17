package privatefs

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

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
		var hasUser, hasSystem bool
		for index := uint32(0); index < uint32(dacl.AceCount); index++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(dacl, index, &ace); err != nil {
				t.Fatal(err)
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			hasUser = hasUser || sid.Equals(user.User.Sid)
			hasSystem = hasSystem || sid.IsWellKnown(windows.WinLocalSystemSid)
		}
		if !hasUser || !hasSystem {
			t.Fatalf("未找到当前用户和系统账户的访问权限 (%s): %s", name, descriptor.String())
		}
	}
}
