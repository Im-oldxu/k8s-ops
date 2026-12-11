package main

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 工作目录或预先建好的私密目录归个人账号所有时，该账号可领取令牌。
func bootstrapReader(dir string) string {
	desc, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return ""
	}
	owner, _, err := desc.Owner()
	if err != nil || owner == nil {
		return ""
	}
	_, _, kind, err := owner.LookupAccount("")
	if err != nil || kind != windows.SidTypeUser {
		return ""
	}
	return owner.String()
}

func secretSecurity(reader, readerRights string) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	processSID := user.User.Sid.String()
	dacl := "D:P(A;OICI;FA;;;" + processSID + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if reader != "" && reader != processSID {
		// 读权限仅适用于正在创建的目录或令牌，不继承到主密钥。
		dacl += "(A;;" + readerRights + ";;;" + reader + ")"
	}
	desc, err := windows.SecurityDescriptorFromString(dacl)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: desc}, nil
}

func prepareSecretDir(dir, reader string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	security, err := secretSecurity(reader, "FRFX")
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(path, security); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	return nil
}

func privateTemp(dir, reader string) (*os.File, error) {
	path := filepath.Join(dir, ".provision-"+hex.EncodeToString(randomToken()[:12]))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	security, err := secretSecurity(reader, "FR")
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, security, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}
