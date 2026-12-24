package machine

import (
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// Real disks. Everything else is in memory, read-only by design or elsewhere.
var diskTypes = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "jfs", "reiserfs", "bcachefs", "vfat", "exfat", "ntfs", "ntfs3", "fuseblk"}

// diskPaths lists where disks are mounted below root, each disk once.
func diskPaths(mounts, root string) []string {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	byDevice := map[string]string{}
	for _, line := range strings.Split(mounts, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !slices.Contains(diskTypes, fields[2]) {
			continue
		}
		path, err := filepath.Rel(root, unescape.Replace(fields[1]))
		if err != nil || path == ".." || strings.HasPrefix(path, "../") {
			continue // belongs to the container, not to the machine
		}
		path = filepath.Join("/", path)
		if known, exists := byDevice[fields[0]]; !exists || len(path) < len(known) {
			byDevice[fields[0]] = path
		}
	}
	paths := make([]string, 0, len(byDevice))
	for _, path := range byDevice {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// diskUse counts like df: space reserved for root is neither used nor free.
func diskUse(path string) (float64, bool) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil || stat.Blocks == 0 {
		return 0, false
	}
	used := stat.Blocks - stat.Bfree
	return percent(used, used+stat.Bavail), true
}
