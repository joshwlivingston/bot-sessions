package codex

import "golang.org/x/sys/windows"

// canGrant opens folder for a change to its access list, as Codex's sandbox
// setup helper does. The open fails on a folder such as C:\Windows\Temp,
// where an account without administrator rights lacks the right.
func canGrant(folder string) bool {
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(name, windows.WRITE_DAC|windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}
