package main

import (
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsBootstrapReader(t *testing.T) {
	// 模拟与服务不同的个人 SID，在单账号的测试机上也能验证读权限。
	const reader = "S-1-5-21-1-2-3-1001"
	dir := filepath.Join(t.TempDir(), "private")
	master := filepath.Join(dir, masterFilename)
	token := filepath.Join(dir, bootstrapFilename)
	for _, path := range []string{master, token} {
		if err := createSecretFile(path, reader); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		path string
		want windows.ACCESS_MASK
	}{
		{dir, windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE},
		{token, windows.FILE_GENERIC_READ},
		{master, 0},
	} {
		desc, err := windows.GetNamedSecurityInfo(tc.path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		control, _, err := desc.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("%s: expected a protected DACL, error = %v", filepath.Base(tc.path), err)
		}
		acl, _, err := desc.DACL()
		if err != nil || acl == nil {
			t.Fatalf("%s: missing DACL, error = %v", filepath.Base(tc.path), err)
		}
		var rights windows.ACCESS_MASK
		for i := uint16(0); i < acl.AceCount; i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
				t.Fatal(err)
			}
			if (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String() == reader {
				if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 {
					t.Fatal("reader access must be an allow rule limited to this object")
				}
				rights |= ace.Mask
			}
		}
		if rights != tc.want {
			t.Errorf("%s: reader mask = %#x, want %#x", filepath.Base(tc.path), rights, tc.want)
		}
	}
}
