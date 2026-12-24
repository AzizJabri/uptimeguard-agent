package machine

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadCPU(t *testing.T) {
	ticks, err := readCPU(write(t, "cpu  100 5 45 800 50 0 0 0 30 0\ncpu0 1 2 3 4\n"))
	if err != nil || ticks != (cpuTicks{busy: 150, total: 1000}) {
		t.Error(ticks, err)
	}
	if _, err := readCPU(write(t, "nonsense\n")); err == nil {
		t.Error("nonsense was accepted")
	}
}

func TestReadMemory(t *testing.T) {
	used, err := readMemory(write(t, "MemTotal: 1000 kB\nMemFree: 10 kB\nMemAvailable: 250 kB\n"))
	if err != nil || used != 75 {
		t.Error(used, err)
	}
	if _, err := readMemory(write(t, "MemTotal: 1000 kB\n")); err == nil {
		t.Error("a missing value was accepted")
	}
}

const mounts = `/dev/sda1 / ext4 rw 0 0
/dev/sda1 /var/lib/thing ext4 rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/loop0 /snap/core/1 squashfs ro 0 0
/dev/sdb1 /srv/my\040data xfs rw 0 0
nas:/export /mnt/nas nfs4 rw 0 0
overlay /merged overlay rw 0 0
`

func TestDiskPaths(t *testing.T) {
	if got, want := diskPaths(mounts, "/"), []string{"/", "/srv/my data"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	container := "/dev/sda1 /etc/hosts ext4 rw 0 0\n/dev/sda1 /host ext4 ro 0 0\n/dev/sdb1 /host/srv xfs ro 0 0\n/dev/sdc1 /hosting xfs ro 0 0\n"
	if got, want := diskPaths(container, "/host"), []string{"/", "/srv"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

func TestLimits(t *testing.T) {
	health := Health{CPU: 97.2, Memory: 40, Disks: []Disk{{"/", 93}, {"/srv", 10}}}
	limit := 90.0
	if err := health.Exceeded(Limits{}); err != nil {
		t.Error(err)
	}
	if err := health.Exceeded(Limits{Memory: &limit}); err != nil {
		t.Error(err)
	}
	err := health.Exceeded(Limits{CPU: &limit, Memory: &limit, Disk: &limit})
	if want := "CPU is at 97% (limit 90%), Disk / is 93% full (limit 90%)"; err == nil || err.Error() != want {
		t.Error(err)
	}
}
