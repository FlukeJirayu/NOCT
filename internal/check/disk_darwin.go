package check

import "syscall"

func statfs(path string) (diskUsage, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return diskUsage{}, err
	}
	var name []byte
	for _, c := range s.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	return diskUsage{uint64(s.Bsize), s.Blocks, s.Bfree, s.Bavail, string(name)}, nil
}
