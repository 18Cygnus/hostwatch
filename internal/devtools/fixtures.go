//go:build dev

package devtools

import "time"

const day = 24 * time.Hour

type fixture struct {
	name, group, role, region, provider, address, os string
	cores, ramGiB                                    int
	cpu, mem, disk, load, netMbps                    float64
	uptime                                           time.Duration
	down                                             bool
}

var fixtures = []fixture{
	{"api-prod-01", "Production", "API · Node 22", "Jakarta", "Biznet Gio", "103.28.14.21", "Ubuntu 24.04", 8, 16, 42, 61, 48, 1.84, 38, 41*day + 6*time.Hour, false},
	{"api-prod-02", "Production", "API · Node 22", "Jakarta", "Biznet Gio", "103.28.14.22", "Ubuntu 24.04", 8, 16, 38, 58, 47, 1.52, 35, 41*day + 6*time.Hour, false},
	{"db-primary", "Production", "PostgreSQL 16", "Jakarta", "Biznet Gio", "103.28.14.40", "Ubuntu 24.04", 16, 64, 67, 82, 91, 5.10, 64, 88*day + 2*time.Hour, false},
	{"db-replica", "Production", "PostgreSQL 16 · replica", "Jakarta", "Biznet Gio", "103.28.14.41", "Ubuntu 24.04", 16, 64, 24, 64, 74, 0.92, 22, 88*day + 2*time.Hour, false},
	{"worker-queue", "Production", "BullMQ workers", "Jakarta", "Biznet Gio", "103.28.14.55", "Ubuntu 24.04", 8, 16, 91, 71, 33, 7.62, 18, 12*day + 19*time.Hour, false},
	{"redis-cache", "Production", "Redis 7", "Jakarta", "Biznet Gio", "103.28.14.60", "Ubuntu 24.04", 4, 32, 12, 76, 21, 0.31, 41, 120*day + 4*time.Hour, false},
	{"edge-sg-01", "Edge", "Caddy edge proxy", "Singapore", "Oracle", "152.69.211.4", "Oracle Linux 9", 4, 24, 29, 40, 26, 0.88, 156, 23*day + 11*time.Hour, false},
	{"edge-sg-02", "Edge", "Caddy edge proxy", "Singapore", "Oracle", "152.69.211.9", "Oracle Linux 9", 4, 24, 31, 42, 27, 0.90, 140, 23*day + 11*time.Hour, true},
	{"ci-runner", "Internal", "GitHub Actions runner", "Jakarta", "IDCloudHost", "103.56.148.12", "Debian 12", 8, 16, 55, 49, 67, 2.40, 12, 6*day + 3*time.Hour, false},
	{"monitoring", "Internal", "Prometheus + Loki", "Jakarta", "IDCloudHost", "103.56.148.15", "Debian 12", 4, 8, 18, 53, 62, 0.74, 9, 64*day + 8*time.Hour, false},
	{"staging", "Internal", "Staging stack", "Jakarta", "IDCloudHost", "103.56.148.20", "Ubuntu 24.04", 4, 8, 9, 37, 44, 0.22, 3, 2*day + 21*time.Hour, false},
	{"backup-nas", "Internal", "Restic backup target", "Bandung", "On-prem", "10.20.0.8", "TrueNAS SCALE", 4, 32, 6, 31, 78, 0.18, 2, 203*day + time.Hour, false},
}
