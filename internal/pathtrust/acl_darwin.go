package pathtrust

import (
	"encoding/binary"
	"syscall"
	"unsafe"
)

func trustedGroup(gid uint32) bool {
	return gid == 0 || gid == 80 // wheel and the macOS admin group
}

// getattrlist(2) reports an attrreference followed by the kauth_filesec ACL.
func allowedACL(path string, private bool) bool {
	const (
		extendedSecurity = 0x00400000
		noFollow         = 1
		reportFullSize   = 4
		fileSecuritySize = 44
		fileSecurityID   = 0x012cc16d
		aceSize          = 24
		acePermit        = 1
		aceDeny          = 2
		aceLimit         = 128
	)
	request := struct {
		count, reserved uint16
		common          uint32
		other           [4]uint32
	}{count: 5, common: extendedSecurity}
	var buffer [12 + fileSecuritySize + aceSize*aceLimit]byte
	name, err := syscall.BytePtrFromString(path)
	if err != nil {
		return false
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_GETATTRLIST, uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&request)), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), noFollow|reportFullSize, 0)
	if errno != 0 {
		return false
	}
	order := binary.NativeEndian
	size, length := int(order.Uint32(buffer[:4])), int(order.Uint32(buffer[8:12]))
	if size < 12 || size > len(buffer) {
		return false
	}
	if length == 0 {
		return true
	}
	start := 4 + int(int32(order.Uint32(buffer[4:8])))
	if start < 12 || start > size || length < fileSecuritySize || length > size-start {
		return false
	}
	acl := buffer[start : start+length]
	entries := order.Uint32(acl[36:40])
	if order.Uint32(acl[:4]) != fileSecurityID {
		return false
	}
	if entries == ^uint32(0) {
		return length == fileSecuritySize // KAUTH_FILESEC_NOACL
	}
	if entries > aceLimit || fileSecuritySize+int(entries)*aceSize != length {
		return false
	}
	// Rights other than read/execute/traverse and read-only metadata could
	// change the object, its ACL, or an entry in a directory.
	const readRights = 1<<1 | 1<<3 | 1<<7 | 1<<9 | 1<<11 | 1<<22 | 1<<24
	for at := fileSecuritySize; at < length; at += aceSize {
		kind := order.Uint32(acl[at+16:at+20]) & 15
		rights := order.Uint32(acl[at+20 : at+24])
		if kind != aceDeny && (kind != acePermit || private || rights & ^uint32(readRights) != 0) {
			return false
		}
	}
	return true
}
