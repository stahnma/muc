package models

import "errors"

// ErrHostNotListening is returned when a command request reaches nobody: the
// host is offline, its client is too old to know the subject, or — for update
// and reboot commands — it has not opted in. It lives here so the
// transport and the HTTP layer can agree on it without one importing the other.
var ErrHostNotListening = errors.New("host is not listening for commands")

type System struct {
	Hostname            string   `json:"hostname"`
	Architecture        string   `json:"architecture"`
	Ip                  string   `json:"ip"`
	OS                  string   `json:"os"`
	OSVersion           string   `json:"os_version"`
	UpdatesAvailable    bool     `json:"updates_available"`
	UpdateStatusUnknown bool     `json:"update_status_unknown"`
	LastSeen            string   `json:"last_seen"`
	ClientVersion       string   `json:"client_version"`
	PendingUpdates      []Update `json:"pending_updates"`
	// UpdatesCheckedAt is when the client actually queried its package manager,
	// in UTC. LastSeen above is stamped by the server on receipt and so only
	// means "the host is reachable"; this is what says how old the update data
	// itself is. The two diverge when a client keeps checking in while its
	// package-manager metadata goes stale.
	UpdatesCheckedAt string `json:"updates_checked_at"`
	// UpdateCheckWarnings describes ways the check was incomplete but did not
	// outright fail — repositories the package manager silently skipped, for
	// instance. The pending-update count is then a lower bound.
	UpdateCheckWarnings []string `json:"update_check_warnings,omitempty"`
	CPUModel            string   `json:"cpu_model"`
	CPUCores            int      `json:"cpu_cores"`
	// The hardware facts below arrived with the hardware page; a client from
	// before it leaves them zero, which the page shows as unknown.
	CPUPhysicalCores int     `json:"cpu_physical_cores,omitempty"`
	CPUMaxMHz        float64 `json:"cpu_max_mhz,omitempty"`
	// Virtualization names the hypervisor or container runtime the host is a
	// guest of, or is empty on bare metal.
	Virtualization       string `json:"virtualization,omitempty"`
	MemoryTotalBytes     uint64 `json:"memory_total_bytes"`
	MemoryAvailableBytes uint64 `json:"memory_available_bytes,omitempty"`
	// Disk* describe the root filesystem. DiskMedia is nvme, ssd, hdd, flash
	// (SD card or eMMC) or virtual, or empty when the host could not tell.
	DiskTotalBytes uint64 `json:"disk_total_bytes,omitempty"`
	DiskFreeBytes  uint64 `json:"disk_free_bytes,omitempty"`
	DiskMedia      string `json:"disk_media,omitempty"`
	UptimeSeconds  uint64 `json:"uptime_seconds"`
	RebootRequired bool   `json:"reboot_required"`
	// Tailscale is nil until a host reports tailnet membership, and stays
	// non-nil afterwards — see MergeTailscale.
	Tailscale *Tailscale `json:"tailscale,omitempty"`
	// RemoteUpdatesEnabled is reported by the client: it says the host opted
	// into being patched from the dashboard and has an update command to run.
	// The server offers the button only where this and its own remote_updates
	// setting agree.
	RemoteUpdatesEnabled bool `json:"remote_updates_enabled"`
	// LastUpdateRun is the most recent dashboard-triggered update run, or nil
	// where none has happened. It arrives on its own subject rather than in the
	// check-in, so the subscriber carries it across check-ins.
	LastUpdateRun *UpdateRun `json:"last_update_run,omitempty"`
	// RemoteRebootEnabled is reported by the client: the host opted into being
	// rebooted from the dashboard. Gated like RemoteUpdatesEnabled, by its own
	// pair of flags — a host may allow one without the other.
	RemoteRebootEnabled bool `json:"remote_reboot_enabled"`
	// LastReboot is the most recent dashboard-triggered reboot, or nil where
	// none has happened. Like LastUpdateRun it arrives on its own subject and is
	// carried across check-ins; unlike it, the host cannot report its own end —
	// see Reboot.
	LastReboot *Reboot `json:"last_reboot,omitempty"`
	// BenchmarkSupported is reported by the client: it listens for benchmark
	// commands. Clients from before benchmarks existed leave it false, and the
	// scheduler does not ask them.
	BenchmarkSupported bool `json:"benchmark_supported"`
	// Benchmark is the host's most recent benchmark, or nil where none has
	// run. Like LastUpdateRun it arrives on its own subject and is carried
	// across check-ins.
	Benchmark *Benchmark `json:"benchmark,omitempty"`
	// Inventory* mirror the client's report on its package inventory, which
	// travels on its own subject because the list is far too big to resend
	// with every check-in. The hash is of the last inventory the client
	// actually published, so a server holding a different one knows to ask
	// for it. Status is ok, unsupported or failed; a client from before
	// inventories leaves all four empty.
	InventoryHash        string `json:"inventory_hash,omitempty"`
	InventoryCollectedAt string `json:"inventory_collected_at,omitempty"`
	InventoryStatus      string `json:"inventory_status,omitempty"`
	InventoryError       string `json:"inventory_error,omitempty"`
}

// Benchmark is one run of the client's CPU benchmark: DEFLATE compression of a
// fixed corpus, timed on one thread and then on all of them. Its JSON must stay
// in step with the client's benchmarkRecord.
type Benchmark struct {
	ID          string `json:"id"`
	RequestedBy string `json:"requested_by,omitempty"`
	FinishedAt  string `json:"finished_at"`
	// Version identifies the workload; scores are only comparable within one.
	Version          int     `json:"version"`
	SingleThreadMBps float64 `json:"single_thread_mbps"`
	MultiThreadMBps  float64 `json:"multi_thread_mbps"`
	// Threads is how many workers the multi-threaded half ran.
	Threads         int     `json:"threads"`
	DurationSeconds float64 `json:"duration_seconds"`
}

// BenchmarkAck is a host's immediate answer to a benchmark request. The result
// follows on its own subject some seconds later.
type BenchmarkAck struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

// Reboot records one dashboard-triggered reboot. The client publishes it once,
// as it goes down; the server marks it complete itself when the host's next
// check-in shows a boot time later than the request, because the process that
// would have reported completion did not survive the reboot. Its JSON must stay
// in step with the client's rebootRecord.
type Reboot struct {
	ID     string `json:"id"`
	Status string `json:"status"` // rebooting, rebooted, or failed
	// RequestedBy is the address the dashboard request came from.
	RequestedBy string `json:"requested_by,omitempty"`
	Command     string `json:"command,omitempty"`
	RequestedAt string `json:"requested_at"`
	// FinishedAt is when the host was next seen after the reboot, or when the
	// reboot command failed. Empty while the host is still down.
	FinishedAt string `json:"finished_at,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Reboot statuses. Rebooting is what the client publishes on its way down;
// the other two are how it ends.
const (
	RebootStatusRebooting = "rebooting"
	RebootStatusRebooted  = "rebooted"
	RebootStatusFailed    = "failed"
)

// RebootAck is a host's immediate answer to a reboot request: whether it is
// going down. Like the other acks it says nothing about the outcome, which
// arrives on the result subject — and, for the reboot itself, as the host's next
// check-in.
type RebootAck struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
	Command  string `json:"command,omitempty"`
}

// UpdateRun records one dashboard-triggered update run on a host. The client
// publishes it twice — once when the run starts and once when it ends — and its
// JSON must stay in step with the client's updateRun.
type UpdateRun struct {
	ID     string `json:"id"`
	Status string `json:"status"` // running, succeeded, or failed
	// RequestedBy is the address the dashboard request came from, so the
	// journal and the UI can say who asked.
	RequestedBy string `json:"requested_by,omitempty"`
	Command     string `json:"command,omitempty"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at,omitempty"`
	ExitCode    int    `json:"exit_code"`
	Error       string `json:"error,omitempty"`
	// Output is the tail of the command's combined output — enough to see what
	// went wrong without carrying a whole upgrade log.
	Output string `json:"output,omitempty"`
}

// UpdateAck is a host's immediate answer to an update request: it either took
// the job or said why not.
type UpdateAck struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
	Command  string `json:"command,omitempty"`
}

// CheckInAck is a host's immediate answer to a check-in request. It says only
// that the host will check in: the check-in itself arrives separately, on the
// ordinary check-in subject, because a package-manager query can take longer
// than anyone is willing to hold a request open for.
type CheckInAck struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

type Update struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Source  string `json:"source"`
}
