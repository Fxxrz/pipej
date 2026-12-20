package pathtrust

import (
	"errors"
	"syscall"
)

func trustedGroup(gid uint32) bool { return gid == 0 }

func allowedACL(path string, _ bool) bool {
	// POSIX ACLs use the group mode bits as their mask, but an ACL can
	// grant that mask to a named account outside the trusted group.
	_, err := syscall.Getxattr(path, "system.posix_acl_access", nil)
	return errors.Is(err, syscall.ENODATA) || errors.Is(err, syscall.ENOTSUP)
}
