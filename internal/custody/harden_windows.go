//go:build windows

package custody

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winProcessExtensionPointDisablePolicy = 7
	winProcessImageLoadPolicy             = 10
	winProcessStrictHandleCheckPolicy     = 6

	winImageLoadNoRemoteImages            uint32 = 1 << 0
	winImageLoadNoLowMandatoryLabelImages uint32 = 1 << 1
)

var (
	kernel32Mod                    = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessMitigationPolicy = kernel32Mod.NewProc("SetProcessMitigationPolicy")
)

// HardenProcessMemory restricts Windows process crash UI, protects the current process DACL
// against cross-user / memory-inspection access, and applies best-effort DLL/handle mitigations.
func HardenProcessMemory() error {
	// Suppress crash/WER error boxes that can trigger interactive memory dumps.
	_ = windows.SetErrorMode(windows.SEM_FAILCRITICALERRORS | windows.SEM_NOGPFAULTERRORBOX)

	// Restrict the current process DACL strictly to the current user SID (plus minimal
	// Service Control Manager stop/query rights for LocalSystem) with inheritance disabled.
	var firstErr error
	if tok, err := windows.OpenCurrentProcessToken(); err == nil {
		defer tok.Close()
		if user, uErr := tok.GetTokenUser(); uErr == nil && user != nil && user.User.Sid != nil {
			entries := []windows.EXPLICIT_ACCESS{{
				AccessPermissions: windows.PROCESS_ALL_ACCESS,
				AccessMode:        windows.GRANT_ACCESS,
				Inheritance:       windows.NO_INHERITANCE,
				Trustee: windows.TRUSTEE{
					TrusteeForm:  windows.TRUSTEE_IS_SID,
					TrusteeType:  windows.TRUSTEE_IS_USER,
					TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
				},
			}}
			if sysSID, sErr := windows.CreateWellKnownSid(windows.WinLocalSystemSid); sErr == nil && !windows.EqualSid(sysSID, user.User.Sid) {
				entries = append(entries, windows.EXPLICIT_ACCESS{
					AccessPermissions: windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE | windows.PROCESS_TERMINATE,
					AccessMode:        windows.GRANT_ACCESS,
					Inheritance:       windows.NO_INHERITANCE,
					Trustee: windows.TRUSTEE{
						TrusteeForm:  windows.TRUSTEE_IS_SID,
						TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
						TrusteeValue: windows.TrusteeValueFromSID(sysSID),
					},
				})
			}
			if acl, aErr := windows.ACLFromEntries(entries, nil); aErr == nil {
				if secErr := windows.SetSecurityInfo(
					windows.CurrentProcess(),
					windows.SE_KERNEL_OBJECT,
					windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
					nil,
					nil,
					acl,
					nil,
				); secErr != nil && firstErr == nil {
					firstErr = secErr
				}
			} else if firstErr == nil {
				firstErr = aErr
			}
		} else if uErr != nil && firstErr == nil {
			firstErr = uErr
		}
	} else {
		firstErr = err
	}

	// Best-effort Windows process mitigation policies (supported on Windows 8+/10+):
	// disable legacy extension points (AppInit_DLLs / hooks), strict handle checks,
	// and block remote UNC / low-integrity DLL image loads.
	if procSetProcessMitigationPolicy.Find() == nil {
		var extPolicy uint32 = 1 // DisableExtensionPoints
		_, _, _ = procSetProcessMitigationPolicy.Call(
			uintptr(winProcessExtensionPointDisablePolicy),
			uintptr(unsafe.Pointer(&extPolicy)),
			unsafe.Sizeof(extPolicy),
		)
		var imgPolicy uint32 = winImageLoadNoRemoteImages | winImageLoadNoLowMandatoryLabelImages
		_, _, _ = procSetProcessMitigationPolicy.Call(
			uintptr(winProcessImageLoadPolicy),
			uintptr(unsafe.Pointer(&imgPolicy)),
			unsafe.Sizeof(imgPolicy),
		)
		var handlePolicy uint32 = 1 // RaiseExceptionOnInvalidHandleReference
		_, _, _ = procSetProcessMitigationPolicy.Call(
			uintptr(winProcessStrictHandleCheckPolicy),
			uintptr(unsafe.Pointer(&handlePolicy)),
			unsafe.Sizeof(handlePolicy),
		)
	}
	return firstErr
}
