package main

import (
	"strings"
	"syscall"
	"unsafe"
)

func configMayExposeSecrets(path string) bool {
	const fileObject = 1
	const daclInformation = 4
	const sddlRevision = 1

	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	advapi := syscall.NewLazyDLL("advapi32.dll")
	var descriptor uintptr
	status, _, _ := advapi.NewProc("GetNamedSecurityInfoW").Call(
		uintptr(unsafe.Pointer(name)), fileObject, daclInformation, 0, 0, 0, 0, uintptr(unsafe.Pointer(&descriptor)))
	if status != 0 {
		return false
	}
	defer syscall.LocalFree(syscall.Handle(descriptor))

	var acl *uint16
	var length uint32
	ok, _, _ := advapi.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW").Call(
		descriptor, sddlRevision, daclInformation, uintptr(unsafe.Pointer(&acl)), uintptr(unsafe.Pointer(&length)))
	if ok == 0 || acl == nil {
		return false
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(acl))))

	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return false
	}
	return broadConfigACL(syscall.UTF16ToString(unsafe.Slice(acl, length)), sid)
}

func broadConfigACL(sddl, currentSID string) bool {
	if strings.Contains(sddl, "NO_ACCESS_CONTROL") {
		return true
	}
	for _, ace := range strings.Split(sddl, "(")[1:] {
		fields := strings.SplitN(strings.TrimSuffix(ace, ")"), ";", 7)
		if len(fields) < 6 {
			continue
		}
		switch fields[0] {
		case "A", "OA", "XA", "ZA":
			trustee := fields[5]
			switch trustee {
			case currentSID, "SY", "BA":
			case "LA":
				if !strings.HasSuffix(currentSID, "-500") {
					return true
				}
			default:
				return true
			}
		}
	}
	return false
}
