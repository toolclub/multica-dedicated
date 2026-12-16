//go:build windows

package taskidentity

import (
	"errors"

	"golang.org/x/sys/windows"
)

func privateDescriptor(dir bool) (*windows.SECURITY_DESCRIPTOR, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	flags := ""
	if dir {
		flags = "OICI"
	}
	return windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + u.User.Sid.String() + ")")
}

func securePath(path string, dir bool) error {
	sd, err := privateDescriptor(dir)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func checkPrivate(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	file, err := privateDescriptor(false)
	if err != nil {
		return err
	}
	dir, err := privateDescriptor(true)
	if err != nil {
		return err
	}
	if sd.String() != file.String() && sd.String() != dir.String() {
		return errors.New("task identity: unsafe private ACL")
	}
	return nil
}
