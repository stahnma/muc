package nats

import (
	"encoding/json"
	"errors"
	"server/models"
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
)

// memStore is a minimal in-memory Storage for driving the message handlers
// directly, without a NATS connection.
type memStore struct {
	systems map[string]models.System
	saves   int
	ops     []models.Operation
}

func newMemStore(systems ...models.System) *memStore {
	s := &memStore{systems: map[string]models.System{}}
	for _, system := range systems {
		s.systems[system.Hostname] = system
	}
	return s
}

func (s *memStore) SaveSystem(hostname string, system models.System) error {
	s.saves++
	s.systems[hostname] = system
	return nil
}

func (s *memStore) GetSystem(hostname string) (models.System, error) {
	system, ok := s.systems[hostname]
	if !ok {
		return models.System{}, errMissing{}
	}
	return system, nil
}

func (s *memStore) GetAllSystems() ([]models.System, error) {
	all := make([]models.System, 0, len(s.systems))
	for _, system := range s.systems {
		all = append(all, system)
	}
	return all, nil
}

func (s *memStore) DeleteSystem(hostname string) error {
	delete(s.systems, hostname)
	return nil
}

func (s *memStore) SubscribeToUpdates() <-chan models.System { return make(chan models.System) }

// Groups play no part in the NATS handlers — nothing a client publishes can
// change a group — so memStore satisfies the interface and does nothing.
func (s *memStore) GetAllGroups() ([]models.Group, error) { return nil, nil }
func (s *memStore) GetGroup(name string) (models.Group, error) {
	return models.Group{}, errors.New("group not found")
}
func (s *memStore) SaveGroup(group models.Group) error                   { return nil }
func (s *memStore) DeleteGroup(name string) error                        { return nil }
func (s *memStore) RenameGroup(oldName, newName string) error            { return nil }
func (s *memStore) SetHostGroups(hostname string, groups []string) error { return nil }

func (s *memStore) AppendOperation(op models.Operation) error {
	s.ops = append(s.ops, op)
	return nil
}
func (s *memStore) GetOperations(hostname string, before uint64, limit int) ([]models.Operation, error) {
	return s.ops, nil
}

type errMissing struct{}

func (errMissing) Error() string { return "not found" }

func msg(t *testing.T, subject string, payload any) *nats.Msg {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return &nats.Msg{Subject: subject, Data: data}
}

// TestUpdateResultHandlerRecordsRun covers the path that puts a run on the
// dashboard: the result arrives on its own subject and has to be attached to
// the host named by that subject.
func TestUpdateResultHandlerRecordsRun(t *testing.T) {
	store := newMemStore(models.System{Hostname: "smallboi"})
	run := models.UpdateRun{ID: "abc", Status: "succeeded", StartedAt: "2026-07-31T23:38:02Z"}

	updateResultHandler(store)(msg(t, "systems.results.update.smallboi", run))

	got := store.systems["smallboi"].LastUpdateRun
	if got == nil {
		t.Fatal("LastUpdateRun is nil; the run was not recorded")
	}
	if got.ID != "abc" || got.Status != "succeeded" {
		t.Errorf("LastUpdateRun = %+v, want the published run", got)
	}
}

// TestUpdateResultHandlerUsesTheSubjectHostname pins that the payload cannot
// claim to be about another host: the subject is the only authority on which
// system a result belongs to.
func TestUpdateResultHandlerUsesTheSubjectHostname(t *testing.T) {
	store := newMemStore(models.System{Hostname: "smallboi"}, models.System{Hostname: "bigboi"})

	updateResultHandler(store)(msg(t, "systems.results.update.smallboi", map[string]string{
		"id": "abc", "status": "succeeded", "hostname": "bigboi",
	}))

	if store.systems["bigboi"].LastUpdateRun != nil {
		t.Error("a result published for smallboi was recorded against bigboi")
	}
	if store.systems["smallboi"].LastUpdateRun == nil {
		t.Error("the result was not recorded against the host that published it")
	}
}

// TestUpdateResultHandlerUnknownHost checks an unknown host is dropped rather
// than conjuring a system record with nothing in it but an update run.
func TestUpdateResultHandlerUnknownHost(t *testing.T) {
	store := newMemStore()

	updateResultHandler(store)(msg(t, "systems.results.update.ghost", models.UpdateRun{ID: "abc"}))

	if store.saves != 0 {
		t.Errorf("saved %d systems for a host that has never checked in, want 0", store.saves)
	}
}

// TestCheckInKeepsTheLastUpdateRun is the reason the carry-forward exists: the
// client does not report the run in its check-in, so without this the record of
// an update would vanish within five minutes of the run finishing.
func TestCheckInKeepsTheLastUpdateRun(t *testing.T) {
	previous := models.System{
		Hostname:      "smallboi",
		LastUpdateRun: &models.UpdateRun{ID: "abc", Status: "succeeded"},
	}
	store := newMemStore(previous)

	checkInHandler(store, nil)(msg(t, "systems.updates.smallboi", models.System{
		Hostname:         "smallboi",
		UpdatesAvailable: true,
	}))

	got := store.systems["smallboi"]
	if got.LastUpdateRun == nil {
		t.Fatal("LastUpdateRun was dropped by an ordinary check-in")
	}
	if got.LastUpdateRun.ID != "abc" {
		t.Errorf("LastUpdateRun.ID = %q, want the previous run's %q", got.LastUpdateRun.ID, "abc")
	}
	if !got.UpdatesAvailable {
		t.Error("the check-in's own fields were not saved")
	}
}

// TestCheckInCarriesTheOptIn guards the field the dashboard keys its button on:
// it comes from the client on every check-in, so a client that stops reporting
// it must stop offering the button too.
func TestCheckInCarriesTheOptIn(t *testing.T) {
	store := newMemStore(models.System{Hostname: "smallboi", RemoteUpdatesEnabled: true})

	checkInHandler(store, nil)(msg(t, "systems.updates.smallboi", models.System{
		Hostname:             "smallboi",
		RemoteUpdatesEnabled: false,
	}))

	if store.systems["smallboi"].RemoteUpdatesEnabled {
		t.Error("RemoteUpdatesEnabled stayed true after the client stopped reporting it")
	}
}

func TestRebootResultHandlerRecordsReboot(t *testing.T) {
	store := newMemStore(models.System{Hostname: "smallboi"})

	rebootResultHandler(store)(msg(t, "systems.results.reboot.smallboi", models.Reboot{
		ID:          "abc",
		Status:      models.RebootStatusRebooting,
		RequestedBy: "192.168.1.20",
		RequestedAt: "2026-09-18T12:00:00Z",
	}))

	got := store.systems["smallboi"].LastReboot
	if got == nil {
		t.Fatal("LastReboot not recorded")
	}
	if got.ID != "abc" || got.Status != models.RebootStatusRebooting || got.RequestedBy != "192.168.1.20" {
		t.Errorf("LastReboot = %+v, want the published record", got)
	}
}

func TestRebootResultHandlerUnknownHost(t *testing.T) {
	store := newMemStore()

	rebootResultHandler(store)(msg(t, "systems.results.reboot.ghost", models.Reboot{ID: "abc"}))

	if store.saves != 0 {
		t.Errorf("saved %d systems for a reboot result from an unknown host, want 0", store.saves)
	}
}

// TestCheckInCompletesTheReboot is how a reboot ends: the host cannot say it
// came back, so a check-in whose uptime puts the boot after the request does.
func TestCheckInCompletesTheReboot(t *testing.T) {
	requestedAt := time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	store := newMemStore(models.System{
		Hostname:      "smallboi",
		UptimeSeconds: 100000,
		LastReboot:    &models.Reboot{ID: "abc", Status: models.RebootStatusRebooting, RequestedAt: requestedAt},
	})

	checkInHandler(store, nil)(msg(t, "systems.updates.smallboi", models.System{
		Hostname:      "smallboi",
		UptimeSeconds: 90, // booted a minute and a half ago: after the request
	}))

	got := store.systems["smallboi"].LastReboot
	if got == nil {
		t.Fatal("LastReboot was dropped by the check-in")
	}
	if got.Status != models.RebootStatusRebooted {
		t.Errorf("status = %q, want %q after a check-in from the rebooted host", got.Status, models.RebootStatusRebooted)
	}
	if got.FinishedAt == "" {
		t.Error("FinishedAt not stamped")
	}
	if got.ID != "abc" || got.RequestedAt != requestedAt {
		t.Errorf("record = %+v, want the original request's id and time kept", got)
	}
}

// TestCheckInKeepsARebootStillPending: a check-in the host managed to publish
// after accepting but before going down must not be mistaken for its return.
func TestCheckInKeepsARebootStillPending(t *testing.T) {
	requestedAt := time.Now().Add(-10 * time.Second).UTC().Format(time.RFC3339)
	store := newMemStore(models.System{
		Hostname:   "smallboi",
		LastReboot: &models.Reboot{ID: "abc", Status: models.RebootStatusRebooting, RequestedAt: requestedAt},
	})

	checkInHandler(store, nil)(msg(t, "systems.updates.smallboi", models.System{
		Hostname:      "smallboi",
		UptimeSeconds: 100000, // up for a day: booted long before the request
	}))

	got := store.systems["smallboi"].LastReboot
	if got == nil || got.Status != models.RebootStatusRebooting {
		t.Errorf("LastReboot = %+v, want it still rebooting", got)
	}
}

func TestResolveRebootLeavesFinishedRecordsAlone(t *testing.T) {
	now := time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)
	for _, status := range []string{models.RebootStatusRebooted, models.RebootStatusFailed} {
		previous := &models.Reboot{Status: status, RequestedAt: "2026-09-18T11:00:00Z", FinishedAt: "2026-09-18T11:05:00Z"}
		got := resolveReboot(previous, 60, now)
		if got != previous {
			t.Errorf("status %q: record was rewritten, want it returned untouched", status)
		}
	}
	if got := resolveReboot(nil, 60, now); got != nil {
		t.Errorf("nil record became %+v", got)
	}
}

// TestResolveRebootNeedsAnUptime: a client that cannot read uptime reports 0,
// which would put the boot at "now" and complete every reboot on the next
// check-in whether or not one happened.
func TestResolveRebootNeedsAnUptime(t *testing.T) {
	now := time.Date(2026, 9, 18, 12, 0, 0, 0, time.UTC)
	previous := &models.Reboot{Status: models.RebootStatusRebooting, RequestedAt: "2026-09-18T11:00:00Z"}

	if got := resolveReboot(previous, 0, now); got.Status != models.RebootStatusRebooting {
		t.Errorf("status = %q with no uptime, want still rebooting", got.Status)
	}
}

func TestCheckInCarriesTheRebootOptIn(t *testing.T) {
	store := newMemStore(models.System{Hostname: "smallboi", RemoteRebootEnabled: true})

	checkInHandler(store, nil)(msg(t, "systems.updates.smallboi", models.System{
		Hostname:            "smallboi",
		RemoteRebootEnabled: false,
	}))

	if store.systems["smallboi"].RemoteRebootEnabled {
		t.Error("RemoteRebootEnabled stayed true after the client stopped reporting it")
	}
}

// TestResultsAreLogged: a run's start and end, and a reboot going down, each
// leave a line in the operations log.
func TestResultsAreLogged(t *testing.T) {
	store := newMemStore(models.System{Hostname: "smallboi"})

	updateResultHandler(store)(msg(t, "systems.results.update.smallboi", models.UpdateRun{ID: "u1", Status: "running"}))
	updateResultHandler(store)(msg(t, "systems.results.update.smallboi", models.UpdateRun{ID: "u1", Status: "failed", ExitCode: 3}))
	rebootResultHandler(store)(msg(t, "systems.results.reboot.smallboi", models.Reboot{ID: "r1", Status: models.RebootStatusRebooting}))

	want := []struct{ action, event, id, detail string }{
		{"update", models.OperationRunning, "u1", ""},
		{"update", models.OperationFailed, "u1", "exited with status 3"},
		{"reboot", models.OperationRebooting, "r1", ""},
	}
	if len(store.ops) != len(want) {
		t.Fatalf("logged %d operations, want %d: %+v", len(store.ops), len(want), store.ops)
	}
	for i, w := range want {
		op := store.ops[i]
		if op.Hostname != "smallboi" || op.Action != w.action || op.Event != w.event || op.ID != w.id || op.Detail != w.detail {
			t.Errorf("ops[%d] = %+v, want %+v", i, op, w)
		}
	}
}

// TestRebootCompletionIsLoggedOnce: the check-in that shows the host came
// back is logged as rebooted, and the ones after it are not.
func TestRebootCompletionIsLoggedOnce(t *testing.T) {
	requested := time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339)
	store := newMemStore(models.System{
		Hostname:   "smallboi",
		LastReboot: &models.Reboot{ID: "r1", Status: models.RebootStatusRebooting, RequestedAt: requested},
	})

	for range 2 {
		checkInHandler(store, nil)(msg(t, "systems.updates.smallboi", models.System{Hostname: "smallboi", UptimeSeconds: 60}))
	}

	if len(store.ops) != 1 {
		t.Fatalf("logged %d operations, want 1: %+v", len(store.ops), store.ops)
	}
	if op := store.ops[0]; op.Action != "reboot" || op.Event != models.OperationRebooted || op.ID != "r1" {
		t.Errorf("logged %+v, want reboot r1 rebooted", op)
	}
}

// TestBenchmarkResultHandlerRecordsAndLogs covers the path that puts a score
// on the hardware page, and the operations log line that goes with it.
func TestBenchmarkResultHandlerRecordsAndLogs(t *testing.T) {
	store := newMemStore(models.System{Hostname: "rog", BenchmarkSupported: true})
	bench := models.Benchmark{ID: "b1", Version: 1, SingleThreadMBps: 31.2, MultiThreadMBps: 250, Threads: 16}

	benchmarkResultHandler(store)(msg(t, "systems.results.benchmark.rog", bench))

	got := store.systems["rog"].Benchmark
	if got == nil || got.MultiThreadMBps != 250 {
		t.Fatalf("Benchmark = %+v, want the published result", got)
	}
	if got.FinishedAt == "" {
		t.Error("a result without a finish time was not stamped")
	}
	ops, _ := store.GetOperations("rog", 0, 10)
	if len(ops) != 1 || ops[0].Action != "benchmark" || ops[0].Event != models.OperationSucceeded {
		t.Fatalf("operations = %+v, want one succeeded benchmark line", ops)
	}
}

// TestCheckInKeepsTheBenchmark: like update runs, benchmarks are not part of
// a check-in, and must outlive the next one.
func TestCheckInKeepsTheBenchmark(t *testing.T) {
	store := newMemStore(models.System{Hostname: "rog", Benchmark: &models.Benchmark{ID: "b1"}})

	checkInHandler(store, nil)(msg(t, "systems.updates.rog", models.System{Hostname: "rog", BenchmarkSupported: true}))

	got := store.systems["rog"]
	if got.Benchmark == nil || got.Benchmark.ID != "b1" {
		t.Fatalf("Benchmark = %+v, want the previous one carried forward", got.Benchmark)
	}
	if !got.BenchmarkSupported {
		t.Error("the check-in's own fields were not saved")
	}
}
