package check

import "syscall"

// fsTypes names the common values of f_type, from linux/magic.h. "overlay" is the root of a container;
// its numbers are those of the host filesystem that holds Docker's data.
var fsTypes = map[uint32]string{
	0xEF53:     "ext4", // also ext2 and ext3
	0x58465342: "xfs",
	0x9123683E: "btrfs",
	0x2FC12FC1: "zfs",
	0xF2F52010: "f2fs",
	0x794C7630: "overlay",
	0x01021994: "tmpfs",
	0x6969:     "nfs",
	0xFF534D42: "cifs",
	0xFE534D42: "smb2",
	0x65735546: "fuse",
	0x73717368: "squashfs",
	0x4D44:     "vfat",
	0x2011BAB0: "exfat",
	0xCA451A4E: "bcachefs",
}

func statfs(path string) (diskUsage, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return diskUsage{}, err
	}
	// The counts are in units of f_frsize. f_bsize can be a larger transfer size, as on NFS.
	return diskUsage{uint64(s.Frsize), s.Blocks, s.Bfree, s.Bavail, fsTypes[uint32(s.Type)]}, nil
}
