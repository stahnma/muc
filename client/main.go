package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/nats-io/nats.go"
	"github.com/stahnma/muc/client/discovery"
	"github.com/stahnma/muc/client/hostinfo"
	"github.com/stahnma/muc/client/inventory"
	"github.com/stahnma/muc/client/metrics"
	"github.com/stahnma/muc/client/updates"
)

var Version = "dev"

// recheckSettleDelay is how long to wait after the last SIGUSR1 before
// re-checking. A single `dnf upgrade` writes the rpm database many times, and
// the last write lands before rpm has finished running scriptlets, so a short
// wait both coalesces the burst into one check and lets the transaction finish.
const recheckSettleDelay = 30 * time.Second

// getEnv gets an environment variable or returns a default value
func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

type System struct {
	Hostname            string           `json:"hostname"`
	Architecture        string           `json:"architecture"`
	Ip                  string           `json:"ip"`
	OS                  string           `json:"os"`
	OSVersion           string           `json:"os_version"`
	UpdatesAvailable    bool             `json:"updates_available"`
	UpdateStatusUnknown bool             `json:"update_status_unknown"`
	PendingUpdates      []updates.Update `json:"pending_updates"`
	// UpdatesCheckedAt is when the package-manager query actually ran, in UTC.
	// The server stamps its own LastSeen on receipt, which only says the host is
	// reachable — this says how old the update data itself is, so a host running
	// on hours-old repo metadata is distinguishable from a freshly checked one.
	UpdatesCheckedAt string `json:"updates_checked_at"`
	// UpdateCheckWarnings describes ways the check was incomplete but did not
	// outright fail — repositories the package manager silently skipped, for
	// instance. The count is then a lower bound rather than an answer.
	UpdateCheckWarnings []string `json:"update_check_warnings,omitempty"`
	ClientVersion       string   `json:"client_version"`
	CPUModel            string   `json:"cpu_model"`
	CPUCores            int      `json:"cpu_cores"`
	CPUPhysicalCores    int      `json:"cpu_physical_cores,omitempty"`
	CPUMaxMHz           float64  `json:"cpu_max_mhz,omitempty"`
	Virtualization      string   `json:"virtualization,omitempty"`
	MemoryTotalBytes    uint64   `json:"memory_total_bytes"`
	MemoryAvailable     uint64   `json:"memory_available_bytes,omitempty"`
	DiskTotalBytes      uint64   `json:"disk_total_bytes,omitempty"`
	DiskFreeBytes       uint64   `json:"disk_free_bytes,omitempty"`
	DiskMedia           string   `json:"disk_media,omitempty"`
	UptimeSeconds       uint64   `json:"uptime_seconds"`
	RebootRequired      bool     `json:"reboot_required"`
	// Tailscale is omitted entirely for hosts with no tailnet membership to
	// report, which is what keeps the dashboard silent about tailnets for
	// fleets that do not use one.
	Tailscale *hostinfo.TailscaleInfo `json:"tailscale,omitempty"`
	// RemoteUpdatesEnabled says this host is listening for update commands and
	// has a command to run. The dashboard offers its update button only for
	// hosts that report it, so a fleet where nothing has opted in shows no
	// buttons at all.
	RemoteUpdatesEnabled bool `json:"remote_updates_enabled"`
	// RemoteRebootEnabled says this host is listening for reboot commands. Its
	// own flag, reported the same way, for the dashboard's reboot button.
	RemoteRebootEnabled bool `json:"remote_reboot_enabled"`
	// BenchmarkSupported says this host is listening for benchmark commands,
	// so the server knows which hosts to ask and which run a client too old
	// to be asked.
	BenchmarkSupported bool `json:"benchmark_supported"`
	// Inventory* describe the package inventory, which travels on its own
	// subject: the list is a few hundred KB, and this record goes out every
	// five minutes. The hash is of the last inventory actually published, so
	// a server holding a different one knows to ask. Status is ok,
	// unsupported or failed.
	InventoryHash        string `json:"inventory_hash,omitempty"`
	InventoryCollectedAt string `json:"inventory_collected_at,omitempty"`
	InventoryStatus      string `json:"inventory_status,omitempty"`
	InventoryError       string `json:"inventory_error,omitempty"`
}

// capabilities is what this client actually listens for, which is not simply
// the config flags: a host that opted into updates but has no update script to
// run must not advertise the capability.
type capabilities struct {
	remoteUpdates bool
	remoteReboot  bool
	benchmark     bool
}

// Collects all system data to prepare for publishing.
func collectSystemData(caps capabilities) (System, error) {
	var system System
	system.RemoteUpdatesEnabled = caps.remoteUpdates
	system.RemoteRebootEnabled = caps.remoteReboot
	system.BenchmarkSupported = caps.benchmark

	// Hostname
	hostname, err := os.Hostname()
	if err != nil {
		return system, err
	}
	system.Hostname = hostname
	system.ClientVersion = Version

	// Architecture
	arch, err := exec.Command("uname", "-m").Output()
	if err != nil {
		return system, err
	}
	system.Architecture = strings.TrimSpace(string(arch))

	// OS and Version
	system.OS = runtime.GOOS
	if runtime.GOOS == "darwin" {
		// macOS version
		out, err := exec.Command("sw_vers", "-productVersion").Output()
		if err != nil {
			slog.Error("Failed to get macOS version", "error", err)
		} else {
			system.OSVersion = strings.TrimSpace(string(out))
		}
	} else if runtime.GOOS == "linux" {
		// Linux OS version
		if _, err := os.Stat("/etc/os-release"); err == nil {
			content, _ := os.ReadFile("/etc/os-release")
			lines := strings.Split(string(content), "\n")
			for _, line := range lines {
				if strings.HasPrefix(line, "PRETTY_NAME=") {
					system.OS = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
				}
			}
		}
	}

	// IP Address
	ip, err := getIPAddress()
	if err != nil {
		slog.Error("Failed to get IP address", "error", err)
	} else {
		system.Ip = ip
	}

	// Pending Updates
	updateStart := time.Now()
	updateResult := updates.GetPendingUpdates()
	updateDuration := time.Since(updateStart).Seconds()

	// Record update check duration (we'll use "unknown" if no manager detected)
	packageManager := "unknown"
	if updateResult.ManagerDetected {
		if runtime.GOOS == "darwin" {
			packageManager = "brew"
		} else if runtime.GOOS == "linux" {
			// Try to detect which Linux package manager was used
			// This is approximate - we check which one detected updates
			packageManager = "linux"
		}
	}
	metrics.UpdateCheckDuration.WithLabelValues(packageManager).Observe(updateDuration)

	system.PendingUpdates = updateResult.Updates
	system.UpdatesAvailable, system.UpdateStatusUnknown = updateResult.Status()
	system.UpdatesCheckedAt = time.Now().UTC().Format(time.RFC3339)
	for _, repo := range updateResult.SkippedRepos {
		system.UpdateCheckWarnings = append(system.UpdateCheckWarnings,
			"repository skipped, update list may be incomplete: "+repo)
	}

	// Hardware, uptime, and reboot-required status (best-effort)
	hw := hostinfo.Collect()
	system.CPUModel = hw.CPUModel
	system.CPUCores = hw.CPUCores
	system.CPUPhysicalCores = hw.CPUPhysicalCores
	system.CPUMaxMHz = hw.CPUMaxMHz
	system.Virtualization = hw.Virtualization
	system.MemoryTotalBytes = hw.MemoryTotalBytes
	system.MemoryAvailable = hw.MemoryAvailableBytes
	system.DiskTotalBytes = hw.DiskTotalBytes
	system.DiskFreeBytes = hw.DiskFreeBytes
	system.DiskMedia = hw.DiskMedia
	system.UptimeSeconds = hw.UptimeSeconds
	system.RebootRequired = hw.RebootRequired
	system.Tailscale = hw.Tailscale

	return system, nil
}

// Publishes system data to NATS
func sendSystemUpdate(nc *nats.Conn, caps capabilities, inv inventoryReport) {
	start := time.Now()
	defer func() {
		duration := time.Since(start).Seconds()
		metrics.NATSPublishDuration.Observe(duration)
	}()

	// Collect system data
	system, err := collectSystemData(caps)
	if err != nil {
		slog.Error("Failed to collect system data", "error", err)
		return
	}
	system.InventoryHash = inv.Hash
	system.InventoryCollectedAt = inv.CollectedAt
	system.InventoryStatus = inv.Status
	system.InventoryError = inv.Error

	// Update pending updates count metric
	metrics.PendingUpdatesCount.Set(float64(len(system.PendingUpdates)))

	// Marshal system data to JSON
	data, err := json.Marshal(system)
	if err != nil {
		slog.Error("Failed to marshal system data", "error", err)
		return
	}

	// Enhanced logging for NATS publishing
	slog.Debug("NATS Publishing Details",
		"nats_url", nc.ConnectedUrl(),
		"client_id", nc.ConnectedClusterName(),
		"reconnects", nc.Stats().Reconnects,
		"messages_in", nc.Stats().InMsgs,
		"messages_out", nc.Stats().OutMsgs,
		"bytes_in", nc.Stats().InBytes,
		"bytes_out", nc.Stats().OutBytes,
		"message_size", len(data),
		"hostname", system.Hostname,
		"ip", system.Ip,
		"updates_available", system.UpdatesAvailable,
		"update_status_unknown", system.UpdateStatusUnknown,
		"update_count", len(system.PendingUpdates))

	// Publish the message
	subject := "systems.updates." + system.Hostname
	slog.Debug("Publishing to subject", "subject", subject, "payload", string(data))

	// Set a context with timeout for the publish operation
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Try to publish with timeout
	// Use buffered channel and ensure goroutine always completes to prevent leaks
	publishChan := make(chan error, 1)
	go func() {
		// Check if context is already cancelled before publishing
		select {
		case <-ctx.Done():
			publishChan <- ctx.Err()
			return
		default:
		}
		publishChan <- nc.Publish(subject, data)
	}()

	select {
	case err := <-publishChan:
		if err != nil {
			if err == ctx.Err() {
				slog.Error("Publish cancelled due to timeout")
			} else {
				slog.Error("Failed to publish message to NATS", "error", err)
			}
			return
		}
		metrics.NATSMessagesPublished.Inc()
		slog.Info("Successfully published to subject", "subject", subject)

		// Try to flush with timeout using context
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer flushCancel()

		flushChan := make(chan error, 1)
		go func() {
			// Check if context is already cancelled before flushing
			select {
			case <-flushCtx.Done():
				flushChan <- flushCtx.Err()
				return
			default:
			}
			flushChan <- nc.Flush()
		}()

		select {
		case err := <-flushChan:
			if err != nil {
				if err == flushCtx.Err() {
					slog.Error("Flush timeout after 5 seconds")
				} else {
					slog.Error("Failed to flush NATS connection", "error", err)
				}
			} else {
				slog.Debug("Successfully flushed NATS connection")
			}
		case <-flushCtx.Done():
			slog.Error("Flush timeout after 5 seconds")
			// Drain the channel in a non-blocking way to prevent goroutine leak
			select {
			case <-flushChan:
			default:
			}
		}

	case <-ctx.Done():
		slog.Error("Publish timeout after 10 seconds")
		// Drain the channel in a non-blocking way to prevent goroutine leak
		// The goroutine will complete when nc.Publish() returns, but we don't wait
		select {
		case <-publishChan:
		default:
		}
	}
}

// Finds the external IP address of the system
func getIPAddress() (string, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "", err
	}

	for _, addr := range addrs {
		// Check if the address is an IP network
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
			ip := ipNet.IP
			// Ensure it's IPv4 and not a link-local address
			if ip.To4() != nil && !ip.IsLinkLocalUnicast() {
				return ip.String(), nil
			}
		}
	}

	return "", fmt.Errorf("no valid external IP address found")
}

func main() {
	// Setup logger with CLI flags (also handles --version)
	_ = setupLogger()

	// Load optional config file (/etc/muc/client.yml or ./client.yml)
	cfg := LoadClientConfig()

	// Determine NATS URL: config/env takes priority, then discovery
	var natsURL string
	if cfg.NATSURL != "" {
		slog.Info("Using NATS URL from config", "url", cfg.NATSURL)
		natsURL = cfg.NATSURL
	} else {
		if cfg.NATSPort != "" && cfg.NATSPort != "4222" {
			os.Setenv("MUC_NATS_PORT", cfg.NATSPort)
		}
		var err error
		natsURL, err = discovery.DiscoverNATSServer()
		if err != nil {
			slog.Error("Failed to discover NATS server", "error", err)
			os.Exit(1)
		}
	}

	// Configure exponential backoff: start at 5s, max 10 minutes
	// Pattern: 5s, 10s, 20s, 40s, 80s, 160s, 320s, 600s (capped)
	backoffConfig := backoff.NewExponentialBackOff()
	backoffConfig.InitialInterval = 5 * time.Second
	backoffConfig.MaxInterval = 10 * time.Minute
	backoffConfig.Multiplier = 2.0
	backoffConfig.MaxElapsedTime = 10 * time.Minute
	backoffConfig.RandomizationFactor = 0

	var nc *nats.Conn
	connectFunc := func() error {
		slog.Info("Attempting to connect to NATS", "url", natsURL)
		var err error
		nc, err = nats.Connect(natsURL,
			nats.Name("System Updates Publisher"),
			nats.Timeout(30*time.Second),      // Increased timeout
			nats.PingInterval(20*time.Second), // Add periodic ping
			nats.MaxPingsOutstanding(5),       // Allow 5 outstanding pings
			nats.MaxReconnects(-1),            // Unlimited reconnections
			nats.ReconnectWait(5*time.Second), // Wait 5 seconds between reconnection attempts
			nats.ReconnectHandler(func(nc *nats.Conn) {
				metrics.NATSReconnects.Inc()
				metrics.NATSConnectionStatus.Set(1)
				slog.Info("Reconnected to NATS", "url", nc.ConnectedUrl())
				slog.Debug("Connection statistics",
					"reconnects", nc.Stats().Reconnects,
					"messages_in", nc.Stats().InMsgs,
					"messages_out", nc.Stats().OutMsgs)
			}),
			nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
				metrics.NATSConnectionStatus.Set(0)
				if err != nil {
					slog.Error("Disconnected from NATS due to error", "error", err)
				} else {
					slog.Info("Disconnected from NATS")
				}
			}),
			nats.ClosedHandler(func(nc *nats.Conn) {
				metrics.NATSConnectionStatus.Set(0)
				slog.Info("Connection to NATS closed", "reason", nc.LastError())
				slog.Debug("Final connection statistics",
					"reconnects", nc.Stats().Reconnects,
					"messages_in", nc.Stats().InMsgs,
					"messages_out", nc.Stats().OutMsgs)
			}),
		)
		if err != nil {
			return err
		}

		// Verify connection is actually ready by flushing
		// This ensures the connection handshake is complete
		if err := nc.FlushTimeout(5 * time.Second); err != nil {
			nc.Close()
			return fmt.Errorf("connection established but flush failed (connection not ready): %w", err)
		}

		return nil
	}

	// Retry connection with exponential backoff
	notifyFunc := func(err error, duration time.Duration) {
		slog.Warn("Connection attempt failed, retrying", "error", err, "retry_in", duration)
	}

	err := backoff.RetryNotify(connectFunc, backoffConfig, notifyFunc)
	if err != nil {
		slog.Error("Failed to connect to NATS after 10 minutes of retrying", "error", err)
		os.Exit(1)
	}
	defer nc.Close()

	metrics.NATSConnectionStatus.Set(1) // Set initial connection status
	slog.Info("Successfully connected to NATS", "url", nc.ConnectedUrl())
	slog.Debug("Server ID", "id", nc.ConnectedServerId())

	// Function to check NATS connection health
	checkConnection := func() bool {
		if !nc.IsConnected() {
			// Log additional diagnostic info
			slog.Debug("Connection check failed",
				"is_connected", nc.IsConnected(),
				"last_error", nc.LastError(),
				"connected_url", nc.ConnectedUrl())
			slog.Warn("NATS connection is not active")
			return false
		}
		return true
	}

	// A finished update run and the dashboard's check-in button both ask the
	// loop below to check in at once. That is not the same request SIGUSR1
	// makes: see the two cases in the loop.
	recheckNow := make(chan struct{}, 1)

	// Both command subjects are addressed to this host by name, so neither
	// listener can be started without knowing it.
	hostname, hostErr := os.Hostname()

	// Check-in commands need no opt-in on either end: they publish what this
	// client publishes anyway, and install nothing. The listener rate-limits
	// them itself.
	if hostErr != nil {
		slog.Error("Hostname is unknown; not listening for check-in commands", "error", hostErr)
	} else if err := startCheckInListener(nc, hostname, recheckNow); err != nil {
		slog.Error("Cannot listen for check-in commands", "error", err)
	}

	// Remote updates are off unless this host opted in, and stay off if it
	// opted in without a usable update command — advertising the capability
	// then would put a button on the dashboard that could only ever fail.
	var caps capabilities

	// Benchmarks, like check-ins, need no opt-in and bound themselves.
	if hostErr != nil {
		slog.Error("Hostname is unknown; not listening for benchmark commands", "error", hostErr)
	} else if err := startBenchmarkListener(nc, hostname); err != nil {
		slog.Error("Cannot listen for benchmark commands", "error", err)
	} else {
		caps.benchmark = true
	}

	// The inventory publisher runs on every client, and so does its command
	// listener: like check-ins, it publishes nothing the client would not
	// publish anyway, and the listener rate-limits itself.
	inv := &inventoryPublisher{
		hostname: hostname,
		now:      time.Now,
		collect:  func() inventory.Result { return inventory.Collect(inventory.HostEnv()) },
		publish: func(subject string, data []byte) error {
			if err := nc.Publish(subject, data); err != nil {
				return err
			}
			// Publish itself refuses an oversized payload, but otherwise only
			// buffers. Flushing is what notices a dead or reconnecting
			// connection, so the publisher does not record a hash for an
			// inventory still sitting in a buffer. A server-side refusal is
			// an asynchronous -ERR and not caught here; the server's hash
			// mismatch then asks again.
			return nc.FlushTimeout(5 * time.Second)
		},
	}
	if hostErr != nil {
		slog.Error("Hostname is unknown; not listening for inventory commands", "error", hostErr)
	} else if err := startInventoryListener(nc, hostname, func() {
		fp, ok := packageDBFingerprint(packageDBFiles)
		inv.refresh(fp, ok, true)
	}); err != nil {
		slog.Error("Cannot listen for inventory commands", "error", err)
	}
	var runner *updateRunner
	if cfg.AllowRemoteUpdates {
		if hostErr != nil {
			slog.Error("Remote updates requested but the hostname is unknown; not listening", "error", hostErr)
		} else if r, err := startUpdateListener(nc, hostname, cfg, recheckNow); err != nil {
			slog.Error("Remote updates requested but cannot be served", "error", err)
		} else {
			runner = r
			caps.remoteUpdates = true
		}
	}

	// Remote reboots have their own opt-in. The listener asks the runner above
	// whether an update is in flight before it accepts; a nil runner answers no.
	if cfg.AllowRemoteReboot {
		if hostErr != nil {
			slog.Error("Remote reboots requested but the hostname is unknown; not listening", "error", hostErr)
		} else if err := startRebootListener(nc, hostname, runner.isRunning); err != nil {
			slog.Error("Remote reboots requested but cannot be served", "error", err)
		} else {
			caps.remoteReboot = true
		}
	}

	// lastDB is the package database as it stood when the last check began.
	// The settle timer compares against it, because the path unit that sends
	// SIGUSR1 also fires on our own reads of the database (see packageDBFiles);
	// re-checking on those would loop forever. It is taken before the check so
	// that a transaction landing mid-check still differs and gets looked at.
	var lastDB string
	var haveDB bool
	check := func() {
		if !checkConnection() {
			return
		}
		lastDB, haveDB = packageDBFingerprint(packageDBFiles)
		// Publishing the inventory before the check-in means the server
		// normally has it by the time the check-in's hash arrives, so it does
		// not ask for it again.
		inv.refresh(lastDB, haveDB, false)
		sendSystemUpdate(nc, caps, inv.report())
	}

	// Send the first update immediately
	check()

	// Run the client as a long-running daemon
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	// Add a separate ticker for connection health checks
	healthTicker := time.NewTicker(30 * time.Second)
	defer healthTicker.Stop()

	// SIGUSR1 asks for an out-of-band re-check. muc-client-recheck.path watches
	// the rpm/dpkg databases and reloads us after a package transaction, so an
	// admin running `dnf upgrade` sees the dashboard catch up in seconds instead
	// of waiting out the poll interval above.
	recheck := make(chan os.Signal, 1)
	signal.Notify(recheck, syscall.SIGUSR1)
	defer signal.Stop(recheck)

	// One transaction writes the package database many times, so coalesce a
	// burst of signals into a single check once things settle.
	settle := newSettleTimer()
	defer settle.disarm()

	for {
		select {
		case <-ticker.C:
			check()
		case <-healthTicker.C:
			checkConnection()
		case <-recheck:
			// Someone else's transaction: it may still be in flight, so wait
			// for the writes behind the signal to stop before looking.
			slog.Debug("Re-check requested; waiting for package transaction to settle",
				"settle", recheckSettleDelay)
			settle.arm(recheckSettleDelay)
		case <-recheckNow:
			// Our own trigger: an update run whose command has already exited,
			// or an operator asking for a check-in from the dashboard. Neither
			// leaves a transaction in flight, so there is nothing to settle —
			// and checking in now is what stops the dashboard from listing the
			// packages a run just installed as still pending.
			//
			// A run wrote the package database too, so the path unit has
			// probably armed the timer above; drop that, because this check
			// answers it.
			slog.Info("Immediate re-check requested; checking in now")
			settle.disarm()
			check()
		case <-settle.C():
			if fp, ok := packageDBFingerprint(packageDBFiles); ok && haveDB && fp == lastDB {
				slog.Debug("Package database unchanged since the last check; not re-checking")
				continue
			}
			slog.Info("Package transaction detected; re-checking for updates")
			check()
		}
	}
}
